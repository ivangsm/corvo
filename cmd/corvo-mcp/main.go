// Command corvo-mcp runs Corvo's MCP JSON-RPC 2.0 server over stdio.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ivangsm/corvo/internal/client"
	"github.com/ivangsm/corvo/internal/codeintel"
	"github.com/ivangsm/corvo/internal/mcp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if code := run(ctx, os.Stdin, os.Stdout, os.Stderr, os.Getenv); code != 0 {
		os.Exit(code)
	}
}

func run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	token := strings.TrimSpace(getenv("CORVO_TOKEN"))
	if token == "" {
		fmt.Fprintln(stderr, "corvo-mcp: CORVO_TOKEN is required and must not be blank")
		return 1
	}
	baseURL := strings.TrimSpace(getenv("CORVO_URL"))
	if baseURL == "" {
		baseURL = client.DefaultBaseURL
	}
	apiClient, err := client.New(client.Config{
		BaseURL: baseURL,
		Token:   token,
	})
	if err != nil {
		fmt.Fprintf(stderr, "corvo-mcp: %v\n", err)
		return 1
	}
	server, err := mcp.New(mcp.Config{
		Client:           apiClient,
		Version:          mcp.DefaultVersion,
		Instructions:     mcp.DefaultInstructions,
		Stderr:           stderr,
		DefaultProjectID: strings.TrimSpace(getenv("CORVO_PROJECT_ID")),
	})
	if err != nil {
		fmt.Fprintf(stderr, "corvo-mcp: %v\n", err)
		return 1
	}
	serveErr := server.Serve(ctx, stdin, stdout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	codeintel.Default().Shutdown(shutdownCtx)
	cancel()
	if serveErr != nil && !errors.Is(serveErr, context.Canceled) {
		fmt.Fprintf(stderr, "corvo-mcp: %v\n", serveErr)
		return 1
	}
	return 0
}
