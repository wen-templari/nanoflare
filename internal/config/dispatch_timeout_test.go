package config

import (
	"strings"
	"testing"
	"time"
)

func TestParseDispatchTimeout(t *testing.T) {
	for input, want := range map[string]time.Duration{"1ms": time.Millisecond, "1.5s": 1500 * time.Millisecond, "2m": 2 * time.Minute, "2147483647ms": 2147483647 * time.Millisecond} {
		if got, err := ParseDispatchTimeout(input); err != nil || got != want {
			t.Errorf("ParseDispatchTimeout(%q) = %v, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "invalid", "30", "0", "-1s", "1ns", "1.0001s", "2147483648ms"} {
		if _, err := ParseDispatchTimeout(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestDispatcherTimeoutBinding(t *testing.T) {
	local := NewRuntimeWriter("", nil)
	remote := NewWriter("", "", "", "")
	local.SetDispatchTimeout(90 * time.Second)
	remote.SetDispatchTimeout(90 * time.Second)
	for _, tc := range []struct {
		options WorkerdOptions
		want    string
	}{
		{WorkerdOptions{}, "30000"},
		{local.RuntimeOptions(), "90000"},
		{remote.RuntimeOptions(), "90000"},
	} {
		generated := DynamicDispatcher(tc.options, "socket", "addr", "broker", "dispatcher")
		if !strings.Contains(generated, `(name = "DISPATCH_TIMEOUT_MS", json = "`+tc.want+`")`) {
			t.Errorf("missing %s ms binding", tc.want)
		}
	}
}
