// Package client provides configuration file management
package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ============================================================
// BUILT-IN DEFAULTS - Change these for your deployment
// ============================================================

const (
	// DefaultServerAddr is the default control server address
	// Change this to your production server when deploying
	DefaultServerAddr = "localhost:4443"

	// DefaultDataAddr is the default data server address
	// Change this to your production server when deploying
	DefaultDataAddr = "localhost:4444"

	// DefaultUseTLS controls whether TLS is used by default
	DefaultUseTLS = false
)

// ============================================================

// deriveDataAddr derives the data server address from the control server address
// e.g., "localhost:4443" -> "localhost:4444", "example.com:4443" -> "example.com:4444"
func deriveDataAddr(serverAddr string) string {
	// Find the last colon (for IPv6 support)
	idx := strings.LastIndex(serverAddr, ":")
	if idx == -1 {
		// No port specified, use default data port
		return serverAddr + ":4444"
	}
	
	host := serverAddr[:idx]
	return host + ":4444"
}

// StoredConfig represents the saved configuration file
type StoredConfig struct {
	Token      string `json:"token,omitempty"`
	ServerAddr string `json:"server,omitempty"`
	DataAddr   string `json:"data_server,omitempty"`
	UseTLS     bool   `json:"use_tls,omitempty"`
}

// ConfigDir returns the configuration directory path
func ConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return filepath.Join(home, ".gatewire"), nil
}

// ConfigPath returns the full path to the config file
func ConfigPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// LoadConfig loads the stored configuration from disk
func LoadConfig() (*StoredConfig, error) {
	path, err := ConfigPath()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Return empty config if file doesn't exist
			return &StoredConfig{}, nil
		}
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	var config StoredConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	return &config, nil
}

// SaveConfig saves the configuration to disk
func SaveConfig(config *StoredConfig) error {
	dir, err := ConfigDir()
	if err != nil {
		return err
	}

	// Create config directory if it doesn't exist
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	path, err := ConfigPath()
	if err != nil {
		return err
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// Write with restricted permissions (user only)
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}

	return nil
}

// ClearConfig removes the stored configuration
func ClearConfig() error {
	path, err := ConfigPath()
	if err != nil {
		return err
	}

	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove config: %w", err)
	}

	return nil
}

// GetEffectiveConfig returns the effective configuration
// Priority: CLI flags > stored config > built-in defaults
func GetEffectiveConfig(flagServer, flagData, flagToken string, flagTLS bool) (*StoredConfig, error) {
	stored, err := LoadConfig()
	if err != nil {
		// If we can't load, just use defaults
		stored = &StoredConfig{}
	}

	result := &StoredConfig{}

	// Server address: flag > stored > default
	if flagServer != "" && flagServer != DefaultServerAddr {
		result.ServerAddr = flagServer
	} else if stored.ServerAddr != "" {
		result.ServerAddr = stored.ServerAddr
	} else {
		result.ServerAddr = DefaultServerAddr
	}

	// Data address: flag > stored > derive from server > default
	if flagData != "" && flagData != DefaultDataAddr {
		result.DataAddr = flagData
	} else if stored.DataAddr != "" {
		result.DataAddr = stored.DataAddr
	} else {
		// Derive data address from server address if using non-default server
		// If server is "host:4443", data should be "host:4444"
		if result.ServerAddr != DefaultServerAddr {
			result.DataAddr = deriveDataAddr(result.ServerAddr)
		} else {
			result.DataAddr = DefaultDataAddr
		}
	}

	// Token: flag > stored
	if flagToken != "" {
		result.Token = flagToken
	} else {
		result.Token = stored.Token
	}

	// TLS: flag > stored > default
	if flagTLS {
		result.UseTLS = true
	} else if stored.UseTLS {
		result.UseTLS = true
	} else {
		result.UseTLS = DefaultUseTLS
	}

	return result, nil
}
