package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/dawgctor/modcdp-mcp/internal/broker"
	"github.com/dawgctor/modcdp-mcp/internal/mcp"
)

const version = "0.2.0"

func parseBrokerConfig(args []string) broker.Config {
	fs := flag.NewFlagSet("modcdp-mcp", flag.ContinueOnError)
	mainPort := fs.Int("main-port", broker.DefaultMainPort, "WebSocket port for main browser profile connections")
	devPort := fs.Int("dev-port", broker.DefaultDevPort, "WebSocket port for dev browser profile connections")
	socketPath := fs.String("socket-path", broker.BrokerSockPath, "Unix domain socket path for broker IPC")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}
	return broker.Config{
		MainPort:   *mainPort,
		DevPort:    *devPort,
		SocketPath: *socketPath,
	}
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Println("modcdp-mcp " + version)
			return
		case "broker":
			// Sub-command: run broker only (used for auto-spawn and LaunchAgent)
			runBrokerOnly(os.Args[2:])
			return
		case "reload-extensions":
			runReloadExtensions(os.Args[2:])
			return
		}
	}

	// Default: run as MCP server (stdio) with embedded broker
	runMCPServer(os.Args[1:])
}

func runBrokerOnly(args []string) {
	cfg := parseBrokerConfig(args)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	b := broker.New(cfg)
	if err := b.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "modcdp-mcp broker: %v\n", err)
		os.Exit(1)
	}
	defer b.Stop()
	<-ctx.Done()
}

func runMCPServer(args []string) {
	cfg := parseBrokerConfig(args)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	b := broker.New(cfg)
	if err := b.Start(ctx); err != nil {
		// Broker already running is OK — we'll use the existing socket
		fmt.Fprintf(os.Stderr, "modcdp-mcp: broker note: %v\n", err)
	} else {
		defer b.Stop()
	}

	// Run MCP server over stdio; blocks until stdin closes
	if err := mcp.RunMcpServer(os.Stdin, os.Stdout, cfg.SocketPath); err != nil {
		fmt.Fprintf(os.Stderr, "modcdp-mcp: serve error: %v\n", err)
		os.Exit(1)
	}
}

func runReloadExtensions(args []string) {
	fs := flag.NewFlagSet("modcdp-mcp reload-extensions", flag.ContinueOnError)
	socketPath := fs.String("socket-path", broker.BrokerSockPath, "Unix domain socket path for broker IPC")
	profile := fs.String("profile", "any", "Target browser or profile query (default: all connected profiles)")
	delayMs := fs.Int("delay-ms", 50, "Delay in ms before chrome.runtime.reload() runs after replying")
	timeoutMs := fs.Int("timeout-ms", 3000, "Per-profile reload acknowledgment timeout in ms")
	jsonOut := fs.Bool("json", false, "Print JSON response")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	req := map[string]interface{}{
		"action":    "reload_extensions",
		"browser":   *profile,
		"timeoutMs": *timeoutMs,
		"params": map[string]interface{}{
			"delay_ms": *delayMs,
		},
	}

	resp, err := mcp.SendToBroker(*socketPath, req, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "modcdp-mcp reload-extensions: %v\n", err)
		os.Exit(1)
	}

	if errObj, hasErr := resp["error"]; hasErr && errObj != nil {
		if *jsonOut {
			out, _ := json.MarshalIndent(resp, "", "  ")
			fmt.Println(string(out))
		} else {
			fmt.Fprintf(os.Stderr, "modcdp-mcp reload-extensions: %v\n", errObj)
		}
		os.Exit(1)
	}

	failed := intFromMap(resp, "failed")
	if *jsonOut {
		out, err := json.MarshalIndent(resp, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "modcdp-mcp reload-extensions: marshal error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
	} else {
		requested := intFromMap(resp, "requested")
		reloaded := intFromMap(resp, "reloaded")
		fmt.Printf("Reloaded %d/%d extension profile(s) (failed: %d)\n", reloaded, requested, failed)
		if results, ok := resp["results"].([]interface{}); ok {
			for _, item := range results {
				r, ok := item.(map[string]interface{})
				if !ok {
					continue
				}
				slotID, _ := r["slot_id"].(string)
				brand, _ := r["browser_brand"].(string)
				profileName, _ := r["profile_name"].(string)
				status, _ := r["status"].(string)
				errMsg, _ := r["error"].(string)
				if profileName == "" {
					profileName = "-"
				}
				if errMsg != "" {
					fmt.Printf("  - %s (%s / %s): %s (%s)\n", slotID, brand, profileName, status, errMsg)
				} else {
					fmt.Printf("  - %s (%s / %s): %s\n", slotID, brand, profileName, status)
				}
			}
		}
	}

	if failed > 0 {
		os.Exit(1)
	}
}

func intFromMap(m map[string]interface{}, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}
