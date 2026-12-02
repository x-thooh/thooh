// Package config loads thooh's single configuration file
// (thooh.yaml / ~/.thooh/config.yaml / embedded default).
package config

import (
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Resolution paths and embedded fallback.
const (
	projectConfigName = "thooh.yaml"
	userConfigDir     = ".thooh"
	userConfigName    = "config.yaml"

	defaultModel           = "claude-opus-5"
	defaultOpenAIModel     = "gpt-6.1-sol"
	defaultCodexModel      = "gpt-6.1-sol"
	defaultOpenRouterModel = "anthropic/claude-sonnet-5"
	defaultGoogleModel     = "gemini-3.5-flash"
	defaultProvider        = "anthropic"

	// OpenAI auth modes (the openai_auth config key).
	OpenAIAuthAPIKey       = "api_key"
	OpenAIAuthSubscription = "subscription"
)

//go:embed defaults/thooh.yaml
var embeddedConfigYAML []byte

// Config is the parsed thooh.yaml.
type Config struct {
	// Provider selects the LLM backend: "anthropic" (default), "openai", "openrouter", or "google".
	Provider string `yaml:"provider"`
	// OpenAIAuth selects how the "openai" provider authenticates: "api_key"
	// (default, uses OPENAI_API_KEY) or "subscription" (ChatGPT/Codex
	// device-code credentials via `thooh login`). This also applies when OpenAI
	// is selected through /model while another provider is the startup default.
	OpenAIAuth string `yaml:"openai_auth"`
	// OpenAIBaseURL points the "openai" provider (api_key auth) at an
	// OpenAI-compatible gateway, e.g. http://127.0.0.1:3425/v1. It must serve
	// the Responses API. Empty means OpenAI itself.
	OpenAIBaseURL string     `yaml:"openai_base_url"`
	Model         string     `yaml:"model"`
	Subagents     Backend    `yaml:"subagents"`
	Features      Features   `yaml:"features"`
	Compaction    Compaction `yaml:"compaction"`
	// ToolApprovals lists optional interactive tool names and Bash prefixes.
	ToolApprovals []string  `yaml:"tool_approvals"`
	Output        Output    `yaml:"output"`
	MCP           MCPConfig `yaml:"mcp"`

	// source records where this config was loaded from (a file path or
	// "embedded"); surfaced in diagnostics via Source().
	source string
}

// Backend optionally pins chat-spawned subagents to a provider and model.
// A zero value means subagents follow the coordinator's active backend.
type Backend struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

// SubagentsConfigured reports whether subagents use a backend independent of
// the coordinator. parseConfig fills either missing half when one is supplied.
func (c *Config) SubagentsConfigured() bool {
	return c.Subagents.Provider != "" || c.Subagents.Model != ""
}

// Output configures how Thooh renders tool activity during a chat session.
type Output struct {
	// Verbose restores the full tool call/result rendering (complete file
	// contents, command output, etc). Defaults to false: Thooh shows live activity
	// and concise completed receipts while still surfacing errors in full.
	Verbose *bool `yaml:"verbose"`
}

// VerboseEnabled reports whether full tool output rendering is on (default: false).
func (c *Config) VerboseEnabled() bool { return featureEnabled(c.Output.Verbose, false) }

// Compaction configures when long transcripts are summarized.
type Compaction struct {
	// ContextWindowTokens is an optional manual override for the active model's
	// context window. When omitted, chat startup uses the compact package's
	// conservative default.
	ContextWindowTokens int `yaml:"context_window_tokens"`
}

// Features toggles optional, layered capabilities. The core agent loop is never
// gated by a feature — only capabilities built on top of it. Each flag is a
// tri-state *bool: nil ("absent from config") falls back to a built-in default,
// so a minimal thooh.yaml still gets the full experience; set a flag to false to
// turn the capability off explicitly.
type Features struct {
	AgentsFile    *bool `yaml:"agents_file"`    // load AGENTS.md into the chat system prompt
	Skills        *bool `yaml:"skills"`         // discover and expand $name and /name skills
	PromptCaching *bool `yaml:"prompt_caching"` // cache the static system prompt prefix
	MCP           *bool `yaml:"mcp"`            // connect configured MCP servers (default: off)
}

// AgentsFileEnabled reports whether AGENTS.md loading is on (default: true).
func (c *Config) AgentsFileEnabled() bool { return featureEnabled(c.Features.AgentsFile, true) }

// SkillsEnabled reports whether skill loading is on (default: true).
func (c *Config) SkillsEnabled() bool { return featureEnabled(c.Features.Skills, true) }

// PromptCachingEnabled reports whether the static system prompt is marked for
// provider-side prompt caching (default: true).
func (c *Config) PromptCachingEnabled() bool {
	return featureEnabled(c.Features.PromptCaching, true)
}

// MCPEnabled reports whether MCP server connection is on (default: false).
func (c *Config) MCPEnabled() bool { return featureEnabled(c.Features.MCP, false) }

// MCP exposure levels. Lazy (the default) hides tools until mcp_search
// loads them; direct declares them at startup; hidden keeps the entry
// configured but unreachable.
const (
	MCPExposureLazy   = "lazy"
	MCPExposureDirect = "direct"
	MCPExposureHidden = "hidden"
)

// MCPServer is one entry of thooh.yaml's mcp.servers map.
type MCPServer struct {
	// Command and Args start a stdio server; URL points at a streamable
	// HTTP server. Exactly one of the two must be set.
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	URL     string   `yaml:"url"`
	// Description is a one-line summary shown in the prompt catalog.
	Description string `yaml:"description"`
	// Exposure controls when tools reach the model: lazy (default), direct,
	// or hidden.
	Exposure string `yaml:"exposure"`
	// Env adds variables for a stdio server; Headers are sent with every
	// HTTP request. Env values, header values, and args elements expand
	// ${VAR} from the thooh process environment.
	Env     map[string]string `yaml:"env"`
	Headers map[string]string `yaml:"headers"`
	// TimeoutS bounds one request in seconds (default 60).
	TimeoutS int `yaml:"timeout_s"`
}

// MCPConfig is the thooh.yaml "mcp" section.
type MCPConfig struct {
	Servers map[string]MCPServer `yaml:"servers"`
}

// validateMCP validates the mcp section after unmarshalling: transport
// exclusivity, exposure enum, name characters, and ${VAR} expansion.
func validateMCP(m *MCPConfig, source string) error {
	if m == nil {
		return nil
	}
	for name, s := range m.Servers {
		if s.Command != "" && s.URL != "" {
			return fmt.Errorf("%s: mcp.servers.%s sets both command and url; pick one transport", source, name)
		}
		if s.Command == "" && s.URL == "" {
			return fmt.Errorf("%s: mcp.servers.%s needs either command (stdio) or url (http)", source, name)
		}
		if s.Exposure == "" {
			continue
		}
		switch s.Exposure {
		case MCPExposureLazy, MCPExposureDirect, MCPExposureHidden:
		default:
			return fmt.Errorf("%s: mcp.servers.%s.exposure must be one of %q, %q, %q (got %q)",
				source, name, MCPExposureLazy, MCPExposureDirect, MCPExposureHidden, s.Exposure)
		}
	}
	return nil
}

// expandEnvvars substitutes each ${NAME} in s with the environment variable
// value. Unset variables expand to empty, which servers reject as bad
// credentials, so the failure surfaces at first use instead of silently
// sending an unwanted literal.
func expandEnvvars(s string) string {
	return os.ExpandEnv(s)
}

// featureEnabled resolves a tri-state flag: nil means "unset — use the
// default"; a non-nil pointer means the user set it explicitly.
func featureEnabled(flag *bool, def bool) bool {
	if flag == nil {
		return def
	}
	return *flag
}

// Load reads the first available config file:
//
//	./thooh.yaml → ~/.thooh/config.yaml → embedded default
//
// First hit wins — no merging.
func Load() (*Config, error) {
	home, _ := os.UserHomeDir()

	for _, path := range configPaths(home) {
		b, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		cfg, err := parseConfig(b, path)
		if err != nil {
			return nil, err
		}
		cfg.source = path
		return cfg, nil
	}

	cfg, err := parseConfig(embeddedConfigYAML, "embedded:thooh.yaml")
	if err != nil {
		return nil, err
	}
	cfg.source = "embedded"
	return cfg, nil
}

func configPaths(home string) []string {
	paths := []string{projectConfigName}
	if home != "" {
		paths = append(paths, filepath.Join(home, userConfigDir, userConfigName))
	}
	return paths
}

func parseConfig(b []byte, source string) (*Config, error) {
	var keys map[string]yaml.Node
	if err := yaml.Unmarshal(b, &keys); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	if _, ok := keys["permissions"]; ok {
		return nil, fmt.Errorf("%s: permissions has been removed; use tool_approvals for optional interactive confirmations", source)
	}
	if _, ok := keys["phases"]; ok {
		return nil, fmt.Errorf("%s: phases has been removed; put each prompt in .thooh/skills/<name>/SKILL.md (a skill named design, plan, build, or review replaces the built-in one)", source)
	}

	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	if c.Provider == "" {
		c.Provider = defaultProvider
	}
	if c.Provider == "openai" && c.OpenAIAuth == "" {
		c.OpenAIAuth = OpenAIAuthAPIKey
	}
	if err := validateOpenAIAuth(c.OpenAIAuth, source); err != nil {
		return nil, err
	}
	baseURL, err := validateOpenAIBaseURL(c.OpenAIBaseURL, c.OpenAIAuth, source)
	if err != nil {
		return nil, err
	}
	c.OpenAIBaseURL = baseURL
	if c.Model == "" {
		c.Model = defaultModelFor(c.Provider, c.OpenAIAuth)
	}
	if c.SubagentsConfigured() {
		if c.Subagents.Provider == "" {
			c.Subagents.Provider = c.Provider
		}
		if !knownProvider(c.Subagents.Provider) {
			return nil, fmt.Errorf("%s: subagents.provider must be one of %q, %q, %q, %q (got %q)",
				source, "anthropic", "openai", "openrouter", "google", c.Subagents.Provider)
		}
		if c.Subagents.Model == "" {
			c.Subagents.Model = defaultModelFor(c.Subagents.Provider, c.OpenAIAuth)
		}
	}
	seenApprovals := make(map[string]struct{}, len(c.ToolApprovals))
	approvals := make([]string, 0, len(c.ToolApprovals))
	for i, entry := range c.ToolApprovals {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, fmt.Errorf("%s: tool_approvals[%d] must not be empty", source, i)
		}
		if _, duplicate := seenApprovals[entry]; duplicate {
			continue
		}
		seenApprovals[entry] = struct{}{}
		approvals = append(approvals, entry)
	}
	c.ToolApprovals = approvals
	if err := validateMCP(&c.MCP, source); err != nil {
		return nil, err
	}
	expandMCPEnvvars(&c.MCP)
	return &c, nil
}

// expandMCPEnvvars expands ${VAR} in every server's env values, header
// values, and args elements.
func expandMCPEnvvars(m *MCPConfig) {
	for name, s := range m.Servers {
		for k, v := range s.Env {
			s.Env[k] = expandEnvvars(v)
		}
		for k, v := range s.Headers {
			s.Headers[k] = expandEnvvars(v)
		}
		for i, a := range s.Args {
			s.Args[i] = expandEnvvars(a)
		}
		m.Servers[name] = s
	}
}

func knownProvider(provider string) bool {
	switch provider {
	case "anthropic", "openai", "openrouter", "google":
		return true
	default:
		return false
	}
}

func validateOpenAIAuth(mode, source string) error {
	switch mode {
	case "", OpenAIAuthAPIKey, OpenAIAuthSubscription:
		return nil
	default:
		return fmt.Errorf("%s: openai_auth must be one of %q, %q (got %q)", source, OpenAIAuthAPIKey, OpenAIAuthSubscription, mode)
	}
}

// validateOpenAIBaseURL normalises the gateway address and refuses the one
// combination that would silently do nothing: a base URL with subscription auth,
// whose backend is always chatgpt.com.
func validateOpenAIBaseURL(baseURL, authMode, source string) (string, error) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return "", nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%s: openai_base_url must be an http(s) URL with a host (got %q)", source, baseURL)
	}
	if authMode == OpenAIAuthSubscription {
		return "", fmt.Errorf("%s: openai_base_url only applies to openai_auth %q; the subscription backend is chatgpt.com",
			source, OpenAIAuthAPIKey)
	}
	return baseURL, nil
}

// SubscriptionAuth reports whether the openai provider should authenticate via
// a ChatGPT/Codex subscription rather than an API key.
func (c *Config) SubscriptionAuth() bool {
	return c.Provider == "openai" && c.OpenAIAuth == OpenAIAuthSubscription
}

// defaultModelFor returns the default model when the config omits an explicit
// one, accounting for the openai subscription backend's distinct model ids.
func defaultModelFor(provider, openAIAuth string) string {
	switch provider {
	case "openai":
		if openAIAuth == OpenAIAuthSubscription {
			return defaultCodexModel
		}
		return defaultOpenAIModel
	case "openrouter":
		return defaultOpenRouterModel
	case "google":
		return defaultGoogleModel
	default:
		return defaultModel
	}
}

// Source describes where this Config was loaded from (a file path or
// "embedded"). Useful in error messages and diagnostics.
func (c *Config) Source() string { return c.source }
