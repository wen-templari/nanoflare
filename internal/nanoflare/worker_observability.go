package nanoflare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

type WorkerObservability struct {
	Enabled          *bool              `json:"enabled,omitempty"`
	HeadSamplingRate *float64           `json:"head_sampling_rate,omitempty"`
	Logs             *WorkerLogSettings `json:"logs,omitempty"`
}

type WorkerLogSettings struct {
	Enabled          *bool    `json:"enabled,omitempty"`
	HeadSamplingRate *float64 `json:"head_sampling_rate,omitempty"`
}

func (settings *WorkerObservability) UnmarshalJSON(data []byte) error {
	type wire WorkerObservability
	var input wire
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return fmt.Errorf("observability: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("observability requires a single JSON object")
	}
	if err := (*WorkerObservability)(&input).Validate(); err != nil {
		return err
	}
	*settings = WorkerObservability(input)
	return nil
}

func (settings *WorkerObservability) Validate() error {
	if settings == nil {
		return nil
	}
	for _, rate := range []*float64{settings.HeadSamplingRate, settings.logSamplingRate()} {
		if rate != nil && !(*rate >= 0 && *rate <= 1) {
			return errors.New("observability head_sampling_rate must be between 0 and 1")
		}
	}
	return nil
}

func (settings *WorkerObservability) logSamplingRate() *float64 {
	if settings.Logs == nil {
		return nil
	}
	return settings.Logs.HeadSamplingRate
}

func (settings *WorkerObservability) capturesLogs(sample float64) bool {
	if settings == nil {
		return true
	}
	enabled, rate := settings.Enabled, settings.HeadSamplingRate
	if settings.Logs != nil {
		if settings.Logs.Enabled != nil {
			enabled = settings.Logs.Enabled
		}
		if settings.Logs.HeadSamplingRate != nil {
			rate = settings.Logs.HeadSamplingRate
		}
	}
	return (enabled == nil || *enabled) && (rate == nil || sample < *rate)
}
