package main

import (
	"context"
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
