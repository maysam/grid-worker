package agent

import (
	"flag"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type Config struct {
	APIKey        string   `yaml:"api_key"`
	OllamaURL     string   `yaml:"ollama_url"`
	GatewayURL    string   `yaml:"gateway_url"`
	ExcludeModels []string `yaml:"exclude_models"`
	CatchAll      bool     `yaml:"catch_all"`
	MaxConcurrent int      `yaml:"max_concurrent"`
	ServesFamily  bool     `yaml:"serves_family"`
	DashboardPort int      `yaml:"dashboard_port"`
	// OllamaNumCtx caps the Ollama context window (num_ctx) per request. The KV
	// cache scales with this, so it is the main lever on memory use: leaving it
	// at the model default can balloon a 14B model past 30GB and freeze a 32GB
	// machine. 0 means "use the model default" (no cap).
	OllamaNumCtx int `yaml:"ollama_num_ctx"`
}

func LoadConfig() (*Config, error) {
	cfg := &Config{
		OllamaURL:     "http://localhost:11434",
		GatewayURL:    "https://llmarkt.codehospital.com",
		MaxConcurrent: 1,
		ServesFamily:  true,
		DashboardPort: 3000,
		OllamaNumCtx:  8192,
	}

	cfgPath := configFilePath()
	if data, err := os.ReadFile(cfgPath); err == nil {
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, err
		}
	}

	apiKey := flag.String("api-key", "", "Platform API key")
	ollamaURL := flag.String("ollama", "", "Ollama URL (default: http://localhost:11434)")
	gatewayURL := flag.String("gateway", "", "Gateway URL")
	dashboardPort := flag.Int("port", 0, "Dashboard port (default: 3000, auto-increments if taken)")
	flag.Parse()

	if *apiKey != "" {
		cfg.APIKey = *apiKey
	}
	if *ollamaURL != "" {
		cfg.OllamaURL = *ollamaURL
	}
	if *gatewayURL != "" {
		cfg.GatewayURL = *gatewayURL
	}
	if *dashboardPort != 0 {
		cfg.DashboardPort = *dashboardPort
	}

	return cfg, nil
}

func configFilePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".grid-worker", "config.yaml")
}
