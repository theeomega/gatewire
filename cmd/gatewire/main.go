// Main entry point for gatewire client CLI
package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"gatewire/client"
)

// ANSI color codes
const (
	colorReset  = "\033[0m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorRed    = "\033[31m"
	colorCyan   = "\033[36m"
	colorGray   = "\033[90m"
	colorWhite  = "\033[97m"
	colorBold   = "\033[1m"
)

// Prefixes use bracket labels for command output.
const (
	prefixOK   = colorGreen + "[" + colorBold + "OK" + colorReset + colorGreen + "]" + colorReset
	prefixInfo = colorCyan + "[" + colorBold + "INFO" + colorReset + colorCyan + "]" + colorReset
	prefixWarn = colorYellow + "[" + colorBold + "WARN" + colorReset + colorYellow + "]" + colorReset
	prefixErr  = colorRed + "[" + colorBold + "ERR" + colorReset + colorRed + "]" + colorReset
	prefixFail = colorRed + "[" + colorBold + "FAIL" + colorReset + colorRed + "]" + colorReset
)

var (
	// CLI flags (can override config/defaults)
	flagServer string
	flagData   string
	flagToken  string
	flagTLS    bool

	version = "1.0.0"

	// Request log
	requestsMu sync.Mutex
	requests   []client.RequestInfo
)

func init() {
	// Suppress all log output for clean CLI
	log.SetOutput(io.Discard)
}

func main() {
	rootCmd := &cobra.Command{
		Use:   "gwire",
		Short: "gwire - expose local services to the internet",
		Long: `gwire (Gatewire) is a secure tunneling tool that exposes local services to the internet.
It supports TCP, HTTP, and HTTPS tunnels.

Quick start:
  1. Configure your token (one time):
     gwire config <YOUR_TOKEN>

  2. Create tunnels:
     gwire http 3000
     gwire tcp 22
     gwire https 8080`,
		Aliases: []string{"gatewire"},
	}

	// Global flags (optional - override stored config / built-in defaults)
	rootCmd.PersistentFlags().StringVar(&flagServer, "server", "", "Override server address")
	rootCmd.PersistentFlags().StringVar(&flagData, "data-server", "", "Override data server address")
	rootCmd.PersistentFlags().StringVar(&flagToken, "token", "", "Override authentication token")
	rootCmd.PersistentFlags().BoolVar(&flagTLS, "tls", false, "Use TLS for control connection")

	// Add commands
	rootCmd.AddCommand(configCmd())
	rootCmd.AddCommand(tcpCmd())
	rootCmd.AddCommand(httpCmd())
	rootCmd.AddCommand(httpsCmd())
	rootCmd.AddCommand(statusCmd())
	rootCmd.AddCommand(versionCmd())
	rootCmd.AddCommand(whoamiCmd())

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// configCmd handles the 'config' command for setting up authentication
func configCmd() *cobra.Command {
	var serverFlag string
	cmd := &cobra.Command{
		Use:   "config [token]",
		Short: "Configure authentication and server settings",
		Long: `Setup and manage your Gatewire configuration.

Save token (one-time):
  gwire config <YOUR_TOKEN>
  gwire config <YOUR_TOKEN> --server localhost:4443

Change server:
  gwire config server localhost:4443

Show current config:
  gwire config

Clear config:
  gwire config clear

The config is saved to ~/.gatewire/config.json`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if len(args) == 0 {
				// Show current config
				cfg, err := client.LoadConfig()
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s Failed to load config: %v\n", prefixErr, err)
					os.Exit(1)
				}

				path, _ := client.ConfigPath()
				fmt.Println()
				fmt.Printf("  %s%-12s%s%s\n", colorGray, "Config", colorReset, path)

				if cfg.Token == "" {
					fmt.Printf("  %s%-12s%s%sNot configured%s\n", colorGray, "Status", colorReset, colorYellow, colorReset)
					fmt.Println()
					fmt.Printf("  %s Run: %sgwire config <TOKEN>%s\n", prefixInfo, colorCyan, colorReset)
				} else {
					maskedToken := cfg.Token
					if len(maskedToken) > 8 {
						maskedToken = maskedToken[:4] + "..." + maskedToken[len(maskedToken)-4:]
					}
					fmt.Printf("  %s%-12s%s%sConfigured%s\n", colorGray, "Status", colorReset, colorGreen, colorReset)
					fmt.Printf("  %s%-12s%s%s\n", colorGray, "Token", colorReset, maskedToken)
					fmt.Printf("  %s%-12s%s%s\n", colorGray, "Server", colorReset, valueOrDefault(cfg.ServerAddr, client.DefaultServerAddr))
					fmt.Printf("  %s%-12s%s%s\n", colorGray, "Data", colorReset, valueOrDefault(cfg.DataAddr, client.DefaultDataAddr))
				}
				fmt.Println()
				return
			}

			// Save the token
			token := args[0]
			if token == "" {
				fmt.Fprintf(os.Stderr, "%s Token cannot be empty\n", prefixErr)
				os.Exit(1)
			}

			// Load existing config so we only overwrite what's explicitly provided
			cfg, err := client.LoadConfig()
			if err != nil || cfg == nil {
				cfg = &client.StoredConfig{}
			}

			cfg.Token = token
			if serverFlag != "" {
				cfg.ServerAddr = serverFlag
			}

			if err := client.SaveConfig(cfg); err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to save config: %v\n", prefixErr, err)
				os.Exit(1)
			}

			fmt.Printf("%s Token saved\n", prefixOK)
			if serverFlag != "" {
				fmt.Printf("%s Server set to %s%s%s\n", prefixOK, colorCyan, serverFlag, colorReset)
			}
			fmt.Println()
			fmt.Printf("  %sYou can now run:%s\n", colorGray, colorReset)
			fmt.Printf("    gwire http %s3000%s\n", colorCyan, colorReset)
			fmt.Printf("    gwire tcp %s22%s\n", colorCyan, colorReset)
			fmt.Println()
		},
	}

	// ── gwire config server <addr> ──
	serverCmd := &cobra.Command{
		Use:   "server <address>",
		Short: "Set the tunnel server address",
		Long: `Set the tunnel server you connect to.

Examples:
  gwire config server localhost:4443      # local dev
  gwire config server tunnel.example.com:4443  # production`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			cfg, err := client.LoadConfig()
			if err != nil || cfg == nil {
				cfg = &client.StoredConfig{}
			}
			cfg.ServerAddr = args[0]
			// Auto-derive data address from server
			cfg.DataAddr = ""
			if err := client.SaveConfig(cfg); err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to save: %v\n", prefixErr, err)
				os.Exit(1)
			}
			fmt.Printf("%s Server set to %s%s%s\n", prefixOK, colorCyan, args[0], colorReset)
		},
	}

	// ── gwire config clear ──
	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear saved configuration",
		Run: func(cmd *cobra.Command, args []string) {
			if err := client.ClearConfig(); err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to clear config: %v\n", prefixErr, err)
				os.Exit(1)
			}
			fmt.Printf("%s Configuration cleared\n", prefixOK)
		},
	}

	cmd.AddCommand(serverCmd)
	cmd.AddCommand(clearCmd)

	cmd.Flags().StringVar(&serverFlag, "server", "", "Server address to save (e.g. localhost:4443)")

	return cmd
}

func tcpCmd() *cobra.Command {
	var remotePort int

	cmd := &cobra.Command{
		Use:   "tcp <local_port>",
		Short: "Create a TCP tunnel",
		Long:  "Create a TCP tunnel to expose a local port to a public TCP port",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			localPort := 0
			fmt.Sscanf(args[0], "%d", &localPort)
			if localPort <= 0 {
				fmt.Fprintf(os.Stderr, "%s Invalid port: %s\n", prefixErr, args[0])
				os.Exit(1)
			}

			c := createClient()
			if err := c.Connect(); err != nil {
				fmt.Fprintf(os.Stderr, "%s Connection failed: %v\n", prefixFail, err)
				os.Exit(1)
			}

			tunnel, err := c.CreateTCPTunnel(localPort, remotePort)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to create tunnel: %v\n", prefixFail, err)
				os.Exit(1)
			}

			// Extract host from effective server address
			effectiveCfg, _ := getEffectiveConfig()
			serverHost := effectiveCfg.ServerAddr
			if idx := strings.LastIndex(serverHost, ":"); idx != -1 {
				serverHost = serverHost[:idx]
			}

			// Display tunnel information for TCP.
			printTCPTunnelInfo(c, tunnel, localPort, serverHost)

			waitForShutdown(c)
		},
	}

	cmd.Flags().IntVar(&remotePort, "remote-port", 0, "Requested remote port (optional)")
	return cmd
}

func httpCmd() *cobra.Command {
	var subdomain string

	cmd := &cobra.Command{
		Use:   "http <local_port>",
		Short: "Create an HTTP tunnel",
		Long:  "Create an HTTP tunnel to expose a local HTTP service",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			localPort := 0
			fmt.Sscanf(args[0], "%d", &localPort)
			if localPort <= 0 {
				fmt.Fprintf(os.Stderr, "%s Invalid port: %s\n", prefixErr, args[0])
				os.Exit(1)
			}

			c := createClient()

			// Set up request logging callback
			c.OnRequest = func(req *client.RequestInfo) {
				requestsMu.Lock()
				requests = append(requests, *req)
				if len(requests) > 10 {
					requests = requests[len(requests)-10:]
				}
				requestsMu.Unlock()

				printRequest(req)
			}

			if err := c.Connect(); err != nil {
				fmt.Fprintf(os.Stderr, "%s Connection failed: %v\n", prefixFail, err)
				os.Exit(1)
			}

			tunnel, err := c.CreateHTTPTunnel(localPort, subdomain)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to create tunnel: %v\n", prefixFail, err)
				os.Exit(1)
			}

			// Display tunnel information.
			printTunnelInfo(c, tunnel, localPort, "http")

			waitForShutdown(c)
		},
	}

	cmd.Flags().StringVar(&subdomain, "subdomain", "", "Requested subdomain (optional)")
	return cmd
}

func httpsCmd() *cobra.Command {
	var subdomain string

	cmd := &cobra.Command{
		Use:   "https <local_port>",
		Short: "Create an HTTPS tunnel",
		Long:  "Create an HTTPS tunnel to expose a local HTTP service with TLS termination",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			localPort := 0
			fmt.Sscanf(args[0], "%d", &localPort)
			if localPort <= 0 {
				fmt.Fprintf(os.Stderr, "%s Invalid port: %s\n", prefixErr, args[0])
				os.Exit(1)
			}

			c := createClient()

			// Set up request logging callback
			c.OnRequest = func(req *client.RequestInfo) {
				requestsMu.Lock()
				requests = append(requests, *req)
				if len(requests) > 10 {
					requests = requests[len(requests)-10:]
				}
				requestsMu.Unlock()

				printRequest(req)
			}

			if err := c.Connect(); err != nil {
				fmt.Fprintf(os.Stderr, "%s Connection failed: %v\n", prefixFail, err)
				os.Exit(1)
			}

			tunnel, err := c.CreateHTTPSTunnel(localPort, subdomain)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to create tunnel: %v\n", prefixFail, err)
				os.Exit(1)
			}

			// Display tunnel information.
			printTunnelInfo(c, tunnel, localPort, "https")

			waitForShutdown(c)
		},
	}

	cmd.Flags().StringVar(&subdomain, "subdomain", "", "Requested subdomain (optional)")
	return cmd
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check connection status",
		Long:  "Check connection status with the tunnel server",
		Run: func(cmd *cobra.Command, args []string) {
			cfg, _ := getEffectiveConfig()

			c := createClient()
			if err := c.Connect(); err != nil {
				fmt.Println()
				fmt.Fprintf(os.Stderr, "%s Disconnected\n", prefixFail)
				fmt.Fprintf(os.Stderr, "  %s%-12s%s%v\n", colorGray, "Error", colorReset, err)
				fmt.Println()
				os.Exit(1)
			}

			fmt.Println()
			fmt.Printf("%s Connected\n", prefixOK)
			fmt.Printf("  %s%-12s%s%s\n", colorGray, "Server", colorReset, cfg.ServerAddr)
			fmt.Println()
			c.Disconnect()
		},
	}
}

func whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show current configuration",
		Run: func(cmd *cobra.Command, args []string) {
			cfg, err := getEffectiveConfig()
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s Failed to get config: %v\n", prefixErr, err)
				os.Exit(1)
			}

			if cfg.Token == "" {
				fmt.Println()
				fmt.Printf("%s Not configured\n", prefixWarn)
				fmt.Println()
				fmt.Printf("  %sRun:%s gwire config %s<TOKEN>%s\n", colorGray, colorReset, colorCyan, colorReset)
				fmt.Println()
				os.Exit(1)
			}

			maskedToken := cfg.Token
			if len(maskedToken) > 8 {
				maskedToken = maskedToken[:4] + "..." + maskedToken[len(maskedToken)-4:]
			}

			fmt.Println()
			fmt.Printf("  %s%-12s%s%s\n", colorGray, "Token", colorReset, maskedToken)
			fmt.Printf("  %s%-12s%s%s\n", colorGray, "Server", colorReset, cfg.ServerAddr)
			fmt.Printf("  %s%-12s%s%s\n", colorGray, "Data", colorReset, cfg.DataAddr)
			fmt.Printf("  %s%-12s%s%v\n", colorGray, "TLS", colorReset, cfg.UseTLS)
			fmt.Println()
		},
	}
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("  %sGatewire%s %sv%s%s\n", colorBold, colorReset, colorCyan, version, colorReset)
			fmt.Printf("  %s%-12s%s%s\n", colorGray, "Server", colorReset, client.DefaultServerAddr)
		},
	}
}

func getEffectiveConfig() (*client.StoredConfig, error) {
	return client.GetEffectiveConfig(flagServer, flagData, flagToken, flagTLS)
}

func createClient() *client.Client {
	cfg, err := getEffectiveConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s Failed to load configuration: %v\n", prefixErr, err)
		os.Exit(1)
	}

	if cfg.Token == "" {
		fmt.Fprintf(os.Stderr, "%s No authentication token configured\n\n", prefixErr)
		fmt.Fprintf(os.Stderr, "  %sSet up your token:%s\n", colorGray, colorReset)
		fmt.Fprintf(os.Stderr, "    gwire config %s<YOUR_TOKEN>%s\n\n", colorCyan, colorReset)
		fmt.Fprintf(os.Stderr, "  %sOr pass it directly:%s\n", colorGray, colorReset)
		fmt.Fprintf(os.Stderr, "    gwire http 3000 --token %s<YOUR_TOKEN>%s\n", colorCyan, colorReset)
		os.Exit(1)
	}

	config := client.DefaultConfig()
	config.ServerAddr = cfg.ServerAddr
	config.DataAddr = cfg.DataAddr
	config.Token = cfg.Token
	config.UseTLS = cfg.UseTLS
	config.Quiet = true // Suppress verbose client logs

	return client.NewClient(config)
}

func waitForShutdown(c *client.Client) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	<-sigChan
	fmt.Printf("\n%s Stopping\n", prefixInfo)
	c.Disconnect()
}

func valueOrDefault(value, defaultValue string) string {
	if value == "" {
		return defaultValue
	}
	return value
}

// printTunnelInfo displays the tunnel status for HTTP/HTTPS tunnels
func printTunnelInfo(c *client.Client, tunnel *client.TunnelInfo, localPort int, proto string) {
	fmt.Println()
	fmt.Printf("%s[%sTUNNEL%s%s]%s Established\n", colorGreen, colorBold, colorReset, colorGreen, colorReset)
	fmt.Println()
	fmt.Printf("%s%-12s%s %sOnline%s\n", colorGray, "Status", colorReset, colorGreen, colorReset)
	fmt.Printf("%s%-12s%s %s\n", colorGray, "Account", colorReset, c.ClientID())
	fmt.Printf("%s%-12s%s %s%s%s\n", colorGray, "Forwarding", colorReset, colorCyan, tunnel.PublicURL, colorReset)
	fmt.Printf("%s%-12s%s %s://localhost:%d\n", colorGray, "Local", colorReset, proto, localPort)
	fmt.Println()
	fmt.Printf("%sRecent Requests%s\n", colorGray, colorReset)
}

// printTCPTunnelInfo displays the tunnel status for TCP tunnels
func printTCPTunnelInfo(c *client.Client, tunnel *client.TunnelInfo, localPort int, serverHost string) {
	fmt.Println()
	fmt.Printf("%s[%sTUNNEL%s%s]%s Established\n", colorGreen, colorBold, colorReset, colorGreen, colorReset)
	fmt.Println()
	fmt.Printf("%s%-12s%s %sOnline%s\n", colorGray, "Status", colorReset, colorGreen, colorReset)
	fmt.Printf("%s%-12s%s %s\n", colorGray, "Account", colorReset, c.ClientID())
	fmt.Printf("%s%-12s%s %stcp://%s:%d%s\n", colorGray, "Forwarding", colorReset, colorCyan, serverHost, tunnel.PublicPort, colorReset)
	fmt.Printf("%s%-12s%s localhost:%d\n", colorGray, "Local", colorReset, localPort)
	fmt.Println()
	fmt.Printf("%sWaiting for connections%s\n", colorGray, colorReset)
}

// printRequest displays a single HTTP request in the log format
func printRequest(req *client.RequestInfo) {
	statusColor := colorGreen

	if req.StatusCode >= 400 && req.StatusCode < 500 {
		statusColor = colorYellow
	} else if req.StatusCode >= 500 {
		statusColor = colorRed
	}

	durationStr := formatDuration(req.Duration)

	// Truncate or pad path to fit nicely
	path := req.Path
	if len(path) > 35 {
		path = path[:32] + "..."
	}

	// Build fixed-width status column (e.g. "200 OK", "404 Not Found") padded to 20 chars
	statusStr := fmt.Sprintf("%d %s", req.StatusCode, http.StatusText(req.StatusCode))
	if len(statusStr) > 20 {
		statusStr = statusStr[:20]
	}

	// All columns fixed-width: status(20) method(7) path(35) duration
	fmt.Printf("%s%-20s%s  %-7s %-35s %s%s%s\n",
		statusColor, statusStr, colorReset,
		req.Method, path,
		colorGray, durationStr, colorReset)
}

// formatDuration formats duration in a human-readable way
func formatDuration(d time.Duration) string {
	if d < time.Millisecond {
		return fmt.Sprintf("%dµs", d.Microseconds())
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}
