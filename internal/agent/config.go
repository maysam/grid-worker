package agent

import (
	"flag"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type Config struct {
	APIKey          string   `yaml:"api_key"`
	OllamaURL       string   `yaml:"ollama_url"`
	GatewayURL      string   `yaml:"gateway_url"`
	ExcludeModels   []string `yaml:"exclude_models"`
	CatchAll        bool     `yaml:"catch_all"`
	MaxConcurrent   int      `yaml:"max_concurrent"`
	ServesFamily    bool     `yaml:"serves_family"`
	RefreshInterval int      `yaml:"refresh_interval"`
	DashboardPort   int      `yaml:"dashboard_port"`
}

func LoadConfig() (*Config, error) {
	cfg := &Config{
		OllamaURL:       "http://localhost:11434",
		GatewayURL:      "https://llmarkt.codehospital.com",
		MaxConcurrent:   4,
		ServesFamily:    true,
		RefreshInterval: 300,
		DashboardPort:   3000,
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
