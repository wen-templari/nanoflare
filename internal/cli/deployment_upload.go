package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"

	"github.com/clas/nanoflare/internal/deployupload"
	"github.com/clas/nanoflare/internal/nanoflare"
)

type deploymentSource struct {
	name        string
	contentType string
	diskPath    string
	content     string
	size        int64
}

// Deployment files stay on disk until the HTTP transport asks for their bytes.
// In-memory esbuild output is the sole exception.
func prepareDeploymentFiles(project Project) ([]nanoflare.WorkerFile, []nanoflare.AssetFile, []deploymentSource, error) {
	var files []nanoflare.WorkerFile
	var assets []nanoflare.AssetFile
	var sources []deploymentSource
	if project.bundledFiles != nil {
		for i, file := range project.bundledFiles {
			files = append(files, nanoflare.WorkerFile{Path: file.Path})
			sources = append(sources, deploymentSource{name: fmt.Sprintf("file-%d", i), contentType: "application/javascript", content: file.Content, size: int64(len(file.Content))})
		}
	} else {
		for i, path := range project.Files {
			clean := filepath.Clean(filepath.FromSlash(path))
			if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
				return nil, nil, nil, fmt.Errorf("worker file %q must remain inside the project", path)
			}
			info, err := os.Lstat(clean)
			if err != nil {
				return nil, nil, nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, nil, nil, fmt.Errorf("worker file %q must be a regular file", path)
			}
			kind := "application/javascript"
			if filepath.Ext(clean) == ".wasm" {
				kind = "application/wasm"
			}
			files = append(files, nanoflare.WorkerFile{Path: filepath.ToSlash(clean)})
			sources = append(sources, deploymentSource{name: fmt.Sprintf("file-%d", i), contentType: kind, diskPath: clean, size: info.Size()})
		}
	}
	workerMaps, err := projectSourceMaps(project, files)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, source := range workerMaps {
		sources = append(sources, source)
	}
	if project.Assets.Directory != "" {
		workerMapPaths := make(map[string]bool, len(files))
		for _, file := range files {
			workerMapPaths[filepath.FromSlash(file.Path)+".map"] = true
		}
		root := filepath.Clean(filepath.FromSlash(project.Assets.Directory))
		if root == "." || filepath.IsAbs(root) || root == ".." || strings.HasPrefix(root, ".."+string(filepath.Separator)) {
			return nil, nil, nil, fmt.Errorf("asset directory must remain inside the project")
		}
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("asset path %q must not be a symlink", path)
			}
			if entry.IsDir() {
				return nil
			}
			if workerMapPaths[path] {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("asset path %q must be a regular file", path)
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relative = filepath.ToSlash(relative)
			kind := detectContentType(relative)
			sources = append(sources, deploymentSource{name: fmt.Sprintf("asset-%d", len(assets)), contentType: kind, diskPath: path, size: info.Size()})
			assets = append(assets, nanoflare.AssetFile{Path: relative, ContentType: kind})
			return nil
		})
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if len(sources) > deployupload.MaxFiles {
		return nil, nil, nil, fmt.Errorf("deployment exceeds %d files", deployupload.MaxFiles)
	}
	return files, assets, sources, nil
}

// Worker maps are private diagnostics, associated with the executable at the
// same file index. Static asset maps remain ordinary assets.
func projectSourceMaps(project Project, files []nanoflare.WorkerFile) ([]deploymentSource, error) {
	if project.UploadSourceMaps == nil || !*project.UploadSourceMaps {
		return nil, nil
	}
	maps := []deploymentSource{}
	var total int64
	for i, file := range files {
		extension := filepath.Ext(file.Path)
		if extension != ".js" && extension != ".mjs" && extension != ".cjs" {
			continue
		}
		source := deploymentSource{
			name: fmt.Sprintf("map-%d", i), contentType: "application/source-map",
		}
		if project.bundledFiles != nil {
			if project.bundledSourceMap == "" {
				continue
			}
			source.content = project.bundledSourceMap
			source.size = int64(len(source.content))
		} else {
			mapPath := filepath.FromSlash(file.Path) + ".map"
			info, err := os.Lstat(mapPath)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("Worker source map %q must be a regular file", mapPath)
			}
			source.diskPath = mapPath
			source.size = info.Size()
		}
		total += source.size
		if source.size > nanoflare.MaxSourceMapBytes || total > nanoflare.MaxSourceMapsBytes {
			return nil, fmt.Errorf("%w: Worker source maps exceed the allowed size", nanoflare.ErrDeploymentTooLarge)
		}
		maps = append(maps, source)
	}
	return maps, nil
}

func (r *Runner) requestDeployment(target string, input nanoflare.DeployInput, sources []deploymentSource, output any) error {
	metadata, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if len(metadata) > deployupload.MaxMetadataBytes {
		return fmt.Errorf("deployment metadata exceeds %d bytes", deployupload.MaxMetadataBytes)
	}
	return r.requestWithSender(http.MethodPost, target, output, func(auth AuthConfig) (*http.Response, error) {
		scoped, err := organizationScopedURL(target, auth.ActiveOrgID)
		if err != nil {
			return nil, err
		}
		body, contentType := streamDeployment(metadata, sources)
		defer body.Close()
		request, err := http.NewRequest(http.MethodPost, scoped, body)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", contentType)
		if auth.Token != "" {
			request.Header.Set("Authorization", "Bearer "+auth.Token)
		}
		return r.Client.Do(request)
	})
}

func streamDeployment(metadata []byte, sources []deploymentSource) (io.ReadCloser, string) {
	reader, writer := io.Pipe()
	multipartWriter := multipart.NewWriter(writer)
	go func() {
		err := writeDeployment(multipartWriter, metadata, sources)
		if err == nil {
			err = multipartWriter.Close()
		}
		writer.CloseWithError(err)
	}()
	return reader, multipartWriter.FormDataContentType()
}

func writeDeployment(writer *multipart.Writer, metadata []byte, sources []deploymentSource) error {
	part, err := writer.CreateFormField("metadata")
	if err != nil {
		return err
	}
	if _, err = part.Write(metadata); err != nil {
		return err
	}
	for _, source := range sources {
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename="blob"`, source.name))
		header.Set("Content-Type", source.contentType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return err
		}
		var input io.ReadCloser = io.NopCloser(strings.NewReader(source.content))
		if source.diskPath != "" {
			input, err = os.Open(source.diskPath)
			if err != nil {
				return err
			}
		}
		n, copyErr := io.Copy(part, io.LimitReader(input, source.size+1))
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if n != source.size {
			return fmt.Errorf("deployment file %q changed size during upload; rebuild and retry", source.diskPath)
		}
	}
	return nil
}
