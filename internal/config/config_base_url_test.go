package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_OpenAIBaseURL(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		want    string
		wantErr string
	}{
		{name: "unset", body: "provider: openai\n", want: ""},
		{name: "gateway", body: "provider: openai\nopenai_base_url: http://127.0.0.1:3425/v1\n", want: "http://127.0.0.1:3425/v1"},
		{name: "trimmed", body: "provider: openai\nopenai_base_url: \"  https://gw.example.com/v1  \"\n", want: "https://gw.example.com/v1"},
		{name: "schemeless rejected", body: "openai_base_url: 127.0.0.1:3425/v1\n", wantErr: "openai_base_url"},
		{name: "ftp rejected", body: "openai_base_url: ftp://gw.example.com/v1\n", wantErr: "openai_base_url"},
		{name: "subscription rejected", body: "provider: openai\nopenai_auth: subscription\nopenai_base_url: http://127.0.0.1:3425/v1\n", wantErr: "openai_base_url only applies"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withTempDir(t, func(dir string) {
				t.Setenv("HOME", dir)
				writeFile(t, filepath.Join(dir, "thooh.yaml"), tc.body)
				cfg, err := Load()
				if tc.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
						t.Fatalf("err: got %v want one containing %q", err, tc.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("load: %v", err)
				}
				if cfg.OpenAIBaseURL != tc.want {
					t.Fatalf("openai_base_url: got %q want %q", cfg.OpenAIBaseURL, tc.want)
				}
			})
		})
	}
}
