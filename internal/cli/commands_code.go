package cli

import (
	"context"
	"flag"
	"os"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/codeintel"
)

const (
	codeUsage = `Usage: corvo code <status|warm> [flags]

Subcommands:
  status [--path DIR]                 Detect languages and language server readiness
  warm [--path DIR] [--language LANG] Detect/preinstall and start the language server
`
	codeStatusUsage = `Usage: corvo code status [--path DIR]
`
	codeWarmUsage = `Usage: corvo code warm [--path DIR] [--language go|typescript|python|elixir|dart|rust]
`
)

func (r *runner) dispatchCode(args []string) error {
	sub, rest, err := r.subcommand("code", args, codeUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "status":
		return r.cmdCodeStatus(rest)
	case "warm":
		return r.cmdCodeWarm(rest)
	default:
		return &usageError{msg: "unknown code subcommand " + sub, usage: codeUsage}
	}
}

func (r *runner) cmdCodeStatus(args []string) error {
	fs := flag.NewFlagSet("code status", flag.ContinueOnError)
	pathFlag := fs.String("path", "", "directory to inspect")
	if err := parseFlags(fs, args, codeStatusUsage); err != nil {
		return err
	}
	path := strings.TrimSpace(*pathFlag)
	if path == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		path = cwd
	}
	detections, err := codeintel.Default().Status(path)
	if err != nil {
		return err
	}
	if detections == nil {
		detections = []codeintel.Detection{}
	}
	return r.writeJSON(map[string]any{
		"path":      path,
		"cache_dir": codeintel.Default().CacheDirPath(),
		"languages": detections,
	})
}

func (r *runner) cmdCodeWarm(args []string) error {
	fs := flag.NewFlagSet("code warm", flag.ContinueOnError)
	pathFlag := fs.String("path", "", "directory or file to warm")
	languageFlag := fs.String("language", "", "language override")
	if err := parseFlags(fs, args, codeWarmUsage); err != nil {
		return err
	}
	path := strings.TrimSpace(*pathFlag)
	if path == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		path = cwd
	}
	language := strings.TrimSpace(*languageFlag)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		codeintel.Default().Shutdown(shutdownCtx)
	}()
	if language != "" {
		det, err := codeintel.Default().Warm(r.ctx, path, language)
		if err != nil {
			return err
		}
		return r.writeJSON(det)
	}
	detections, err := codeintel.Default().Status(path)
	if err != nil {
		return err
	}
	if len(detections) == 0 {
		return usagef(codeWarmUsage, "no supported language markers found under %s", path)
	}
	warmed := make([]codeintel.Detection, 0, len(detections))
	for _, det := range detections {
		result, err := codeintel.Default().Warm(r.ctx, det.Root, det.Language)
		if err != nil {
			return err
		}
		warmed = append(warmed, result)
	}
	return r.writeJSON(map[string]any{"languages": warmed})
}
