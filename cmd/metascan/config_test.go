package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, defaultConfig)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadConfigRefuses(t *testing.T) {
	pg := `{"type":"postgres","snapshot":"a.json"%s}`
	with := func(extra string) string { return strings.Replace(pg, "%s", extra, 1) }
	tests := []struct {
		name, sources, wantErr string
	}{
		{"no sources", ``, "sources is empty"},
		{"password in the file", with(`,"dsn":"postgres://u:secret@h/d"`), "name that variable in dsn_env"},
		{"misspelt key", with(`,"schema":["public"]`), `unknown field "schema"`},
		{"unknown type", `{"type":"oracle","snapshot":"a.json"}`, "type must be postgres, mysql or kafka"},
		{"connection string as variable name", `{"type":"postgres","dsn_env":"postgres://u:secret@h/d","snapshot":"a.json"}`, "must be the name of an environment variable"},
		{"brokers as variable name", `{"type":"kafka","brokers_env":"b:9092","snapshot":"a.json"}`, "must be the name of an environment variable"},
		{"no snapshot", `{"type":"postgres"}`, "snapshot is required"},
		{"kafka setting on a database", with(`,"tls":true`), "only for kafka"},
		{"schemas on kafka", `{"type":"kafka","brokers":["b:1"],"schemas":["s"],"snapshot":"a.json"}`, "not for kafka"},
		{"kafka without brokers", `{"type":"kafka","snapshot":"a.json"}`, "either brokers or brokers_env"},
		{"kafka with both", `{"type":"kafka","brokers":["b:1"],"brokers_env":"B","snapshot":"a.json"}`, "either brokers or brokers_env"},
		{"same name", with(`,"dsn_env":"A"`) + `,{"type":"postgres","dsn_env":"B","snapshot":"b.json"}`, `name "postgres" is used twice`},
		{"same snapshot", with(`,"dsn_env":"A"`) + `,{"name":"b","type":"mysql","dsn_env":"B","snapshot":"./a.json"}`, "is used twice"},
		{"two databases, one variable", with(``) + `,{"type":"mysql","dsn_env":"B","snapshot":"b.json"}`, "dsn_env is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := readConfig(writeConfig(t, t.TempDir(), `{"version":"1","sources":[`+tt.sources+`]}`))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("error shows the password: %v", err)
			}
		})
	}
	for content, want := range map[string]string{
		`{"version":"2","sources":[` + with("") + `]}`:                     `unsupported version "2"`,
		`{"version":"1","fail_on":"maybe","sources":[` + with("") + `]}`:   "fail_on must be",
		`{"version":"1","sources":[` + with("") + `]} {"version":"1"}`:     "unexpected data",
		`{"version":"1","sources":[` + with("") + `],"sourcez":["typo"] }`: "unknown field",
	} {
		if _, err := readConfig(writeConfig(t, t.TempDir(), content)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want containing %q", err, want)
		}
	}
}

func TestConfigExampleIsValid(t *testing.T) {
	c, err := readConfig(writeConfig(t, t.TempDir(), configExample))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Sources[0].Name; got != "postgres" {
		t.Errorf("default name = %q, want the type", got)
	}
}

func TestConnection(t *testing.T) {
	env := map[string]string{dsnEnv: "default", "APP": "app", "BROKERS": "a:1, b:2"}
	getenv := func(k string) string { return env[k] }
	tests := []struct {
		name    string
		source  sourceConfig
		want    extractConfig
		wantErr string
	}{
		{"named variable", sourceConfig{Type: "postgres", DSNEnv: "APP", Schemas: []string{"s"}}, extractConfig{source: "postgres", dsn: "app", schemas: []string{"s"}}, ""},
		{"default variable", sourceConfig{Type: "mysql"}, extractConfig{source: "mysql", dsn: "default"}, ""},
		{"variable not set", sourceConfig{Type: "mysql", DSNEnv: "NOPE"}, extractConfig{}, "environment variable NOPE is not set"},
		{"brokers", sourceConfig{Type: "kafka", Brokers: []string{"b:1"}, TLS: true, IncludeInternal: true, AllConfigs: true}, extractConfig{source: "kafka", brokers: []string{"b:1"}, tls: true, includeInternal: true, allConfigs: true}, ""},
		{"brokers variable", sourceConfig{Type: "kafka", BrokersEnv: "BROKERS"}, extractConfig{source: "kafka", brokers: []string{"a:1", "b:2"}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.source.connection(getenv)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("connection() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}
