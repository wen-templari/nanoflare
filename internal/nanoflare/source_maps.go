package nanoflare

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxSourceMapBytes = 4 << 20
const MaxSourceMapsBytes = 8 << 20
const maxSourceMaps = 256

// Retain only mapping data. Embedded source text and symbol names are unnecessary
// for location remapping and never enter the stored diagnostic artifact.
type workerSourceMap struct {
	Version    int      `json:"version"`
	SourceRoot string   `json:"sourceRoot,omitempty"`
	Sources    []string `json:"sources"`
	Mappings   string   `json:"mappings"`
}

func ValidateWorkerSourceMapsSize(sourceMaps map[string]string) error {
	if len(sourceMaps) > maxSourceMaps {
		return fmt.Errorf("%w: too many Worker source maps", ErrDeploymentTooLarge)
	}
	var total int
	for _, data := range sourceMaps {
		if len(data) > MaxSourceMapBytes {
			return fmt.Errorf("%w: Worker source map exceeds %d bytes", ErrDeploymentTooLarge, MaxSourceMapBytes)
		}
		total += len(data)
		if total > MaxSourceMapsBytes {
			return fmt.Errorf("%w: Worker source maps exceed %d bytes", ErrDeploymentTooLarge, MaxSourceMapsBytes)
		}
	}
	return nil
}

func prepareWorkerSourceMaps(files []WorkerFile, sourceMaps map[string]string) (map[string]string, error) {
	if len(sourceMaps) == 0 {
		return nil, nil
	}
	if err := ValidateWorkerSourceMapsSize(sourceMaps); err != nil {
		return nil, err
	}
	modules := make(map[string]bool, len(files))
	for _, file := range files {
		modules[file.Path] = file.Wasm == nil
	}
	cleaned := make(map[string]string, len(sourceMaps))
	for module, data := range sourceMaps {
		if !modules[module] {
			return nil, fmt.Errorf("source map has no matching JavaScript module %q", module)
		}
		var input struct {
			workerSourceMap
			Sections json.RawMessage `json:"sections"`
		}
		if !utf8.ValidString(data) || json.Unmarshal([]byte(data), &input) != nil || input.Version != 3 {
			return nil, fmt.Errorf("source map for %q must be UTF-8 version 3 JSON", module)
		}
		if input.Sections != nil {
			return nil, fmt.Errorf("indexed source maps are unsupported for %q", module)
		}
		sourceMap := input.workerSourceMap
		if err := sourceMap.walk(func(int, int, int, int, int) bool { return true }); err != nil {
			return nil, fmt.Errorf("invalid source mappings for %q", module)
		}
		encoded, err := json.Marshal(sourceMap)
		if err != nil {
			return nil, err
		}
		cleaned[module] = string(encoded)
	}
	return cleaned, ValidateWorkerSourceMapsSize(cleaned)
}

const sourceMapBase64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func sourceMapDelta(segment string, offset *int) (int, bool) {
	var value uint64
	var shift uint
	for *offset < len(segment) && shift < 35 {
		digit := strings.IndexByte(sourceMapBase64, segment[*offset])
		(*offset)++
		if digit < 0 {
			return 0, false
		}
		value |= uint64(digit&31) << shift
		if digit&32 == 0 {
			if value > 1<<32-1 {
				return 0, false
			}
			if value&1 != 0 {
				return -int(value >> 1), true
			}
			return int(value >> 1), true
		}
		shift += 5
	}
	return 0, false
}

var errInvalidSourceMappings = errors.New("invalid source map mappings")

func (m workerSourceMap) walk(visit func(line, column, index, originalLine, originalColumn int) bool) error {
	source, originalLine, originalColumn := 0, 0, 0
	lineNumber := 1
	for line := range strings.SplitSeq(m.Mappings, ";") {
		column := 0
		if line != "" {
			for segment := range strings.SplitSeq(line, ",") {
				var fields [5]int
				n := 0
				for offset := 0; offset < len(segment); n++ {
					if n == len(fields) {
						return errInvalidSourceMappings
					}
					delta, ok := sourceMapDelta(segment, &offset)
					if !ok {
						return errInvalidSourceMappings
					}
					fields[n] = delta
				}
				if n != 1 && n != 4 && n != 5 || fields[0] < 0 {
					return errInvalidSourceMappings
				}
				column += fields[0]
				index := -1
				if n >= 4 {
					source += fields[1]
					originalLine += fields[2]
					originalColumn += fields[3]
					if source < 0 || source >= len(m.Sources) || originalLine < 0 || originalColumn < 0 {
						return errInvalidSourceMappings
					}
					index = source
				}
				if !visit(lineNumber, column, index, originalLine, originalColumn) {
					return nil
				}
			}
		}
		lineNumber++
	}
	return nil
}

var workerStackFrame = regexp.MustCompile(`(?m)^[ \t]*at (?:[^\r\n]*?[ \t(])?((?:file://)?[^\s():]+):(\d+):(\d+)\)?[ \t]*$`)

type stackLocation struct {
	line, column int
	start, end   int
	replacement  string
}

// Remap only frames from the same deployment. Scan each referenced mapping at
// most once per error, and retain input positions to preserve frame order.
func remapWorkerStack(message string, maps map[string]string) string {
	matches := workerStackFrame.FindAllStringSubmatchIndex(message, 16)
	locations := make([]stackLocation, 0, len(matches))
	byModule := make(map[string][]*stackLocation)
	for _, match := range matches {
		module := strings.TrimLeft(strings.TrimPrefix(message[match[2]:match[3]], "file://"), "/")
		if _, exists := maps[module]; !exists {
			continue
		}
		line, errLine := strconv.Atoi(message[match[4]:match[5]])
		column, errColumn := strconv.Atoi(message[match[6]:match[7]])
		if errLine != nil || errColumn != nil || line < 1 || column < 1 {
			continue
		}
		locations = append(locations, stackLocation{line: line, column: column - 1, start: match[2], end: match[7]})
		byModule[module] = append(byModule[module], &locations[len(locations)-1])
	}
	for module, frames := range byModule {
		var sourceMap workerSourceMap
		if json.Unmarshal([]byte(maps[module]), &sourceMap) == nil {
			sourceMap.remapLocations(frames)
		}
	}
	var mapped strings.Builder
	end := 0
	for _, location := range locations {
		if location.replacement == "" {
			continue
		}
		mapped.WriteString(message[end:location.start])
		mapped.WriteString(location.replacement)
		end = location.end
	}
	if end == 0 {
		return message
	}
	mapped.WriteString(message[end:])
	return mapped.String()
}

func (m workerSourceMap) remapLocations(frames []*stackLocation) {
	sort.Slice(frames, func(i, j int) bool {
		return frames[i].line < frames[j].line || frames[i].line == frames[j].line && frames[i].column < frames[j].column
	})
	lastLine, source, originalLine, originalColumn := 0, -1, 0, 0
	replace := func(frame *stackLocation) {
		if frame.line != lastLine || source < 0 || m.Sources[source] == "" {
			return
		}
		name := m.Sources[source]
		if m.SourceRoot != "" && !path.IsAbs(name) && !strings.Contains(name, "://") {
			name = strings.TrimRight(m.SourceRoot, "/") + "/" + name
		}
		if len(name) <= 1024 && !strings.ContainsFunc(name, unicode.IsControl) {
			frame.replacement = fmt.Sprintf("%s:%d:%d", name, originalLine+1, originalColumn+1)
		}
	}
	err := m.walk(func(line, column, index, ol, oc int) bool {
		for len(frames) > 0 && (frames[0].line < line || frames[0].line == line && frames[0].column < column) {
			replace(frames[0])
			frames = frames[1:]
		}
		lastLine, source, originalLine, originalColumn = line, index, ol, oc
		return len(frames) > 0
	})
	if err == nil {
		for _, frame := range frames {
			replace(frame)
		}
	}
}
