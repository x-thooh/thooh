package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEndpointFor(t *testing.T) {
	cases := []struct {
		baseURL string
		want    string
		wantErr bool
	}{
		{baseURL: "", want: defaultEndpoint},
		{baseURL: "http://127.0.0.1:3425/v1", want: "http://127.0.0.1:3425/v1/responses"},
		{baseURL: "http://127.0.0.1:3425/v1/", want: "http://127.0.0.1:3425/v1/responses"},
		{baseURL: "https://gw.example.com", want: "https://gw.example.com/v1/responses"},
		{baseURL: "https://gw.example.com/v1/responses", want: "https://gw.example.com/v1/responses"},
		{baseURL: "127.0.0.1:3425/v1", wantErr: true},
		{baseURL: "ftp://gw.example.com/v1", wantErr: true},
	}
	for _, tc := range cases {
		got, err := EndpointFor(tc.baseURL)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("EndpointFor(%q): got %q, want an error", tc.baseURL, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("EndpointFor(%q): %v", tc.baseURL, err)
		}
		if got != tc.want {
			t.Fatalf("EndpointFor(%q): got %q want %q", tc.baseURL, got, tc.want)
		}
	}
}

func TestModelsListsGatewayCatalogue(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"zeta","name":"Zeta"},
			{"id":"alpha","display_name":"免费组"},
			{"id":"mid"},
			{"id":""}]}`))
	}))
	defer server.Close()

	models, err := Models(context.Background(), server.Client(), server.URL+"/v1")
	if err != nil {
		t.Fatalf("models: %v", err)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("path: got %q want /v1/models", gotPath)
	}
	if len(models) != 3 {
		t.Fatalf("models: got %d want 3 (blank ids dropped)", len(models))
	}
	if models[0].ID != "alpha" || models[0].Name != "免费组" {
		t.Fatalf("first: got %+v want alpha with display_name as name", models[0])
	}
	if models[1].Name != "mid" {
		t.Fatalf("name fallback: got %q want the id when neither name nor display_name is served", models[1].Name)
	}
	if gotAuth != "" {
		t.Fatalf("authorization: got %q want none when OPENAI_API_KEY is unset", gotAuth)
	}
}

func TestModelsRejectsBadGatewayAnswers(t *testing.T) {
	if _, err := Models(context.Background(), nil, ""); err == nil {
		t.Fatal("empty base url: want an error, got none")
	}
	if _, err := Models(context.Background(), nil, "127.0.0.1:3425/v1"); err == nil {
		t.Fatal("schemeless base url: want an error, got none")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	_, err := Models(context.Background(), server.Client(), server.URL)
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err: got %v want the status", err)
	}
}
