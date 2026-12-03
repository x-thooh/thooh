package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestNewWithBaseURL_KeyIsOptionalForGateway(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	client, err := NewWithBaseURL("http://127.0.0.1:3425/v1")
	if err != nil {
		t.Fatalf("unauthenticated gateway should not need a key: %v", err)
	}
	if client.APIKey != "" {
		t.Fatalf("APIKey = %q, want empty", client.APIKey)
	}
	if client.Endpoint != "http://127.0.0.1:3425/v1/responses" {
		t.Fatalf("Endpoint = %q", client.Endpoint)
	}
}

func TestNewWithBaseURL_UsesConfiguredGatewayKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "gw-key")

	client, err := NewWithBaseURL("https://gw.example.com/v1")
	if err != nil {
		t.Fatalf("NewWithBaseURL: %v", err)
	}
	if client.APIKey != "gw-key" {
		t.Fatalf("APIKey = %q, want gw-key", client.APIKey)
	}
}

func TestNew_StillRequiresKeyForOpenAIItself(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")

	if _, err := NewWithBaseURL(""); err == nil {
		t.Fatal("direct OpenAI without a key: want the setup error, got none")
	}
}

func TestDoRequest_AuthorizationHeader(t *testing.T) {
	cases := []struct {
		name string
		key  string
		want string
	}{
		{name: "no key omits header", key: "", want: ""},
		{name: "key is forwarded", key: "gw-key", want: "Bearer gw-key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			client := &Client{
				APIKey:     tc.key,
				Endpoint:   server.URL,
				HTTP:       server.Client(),
				MaxRetries: 1,
				BaseDelay:  time.Millisecond,
			}
			resp, err := client.send(context.Background(), []byte(`{}`))
			if err != nil {
				t.Fatalf("send: %v", err)
			}
			resp.Body.Close()
			if gotAuth != tc.want {
				t.Fatalf("Authorization = %q, want %q", gotAuth, tc.want)
			}
		})
	}
}
