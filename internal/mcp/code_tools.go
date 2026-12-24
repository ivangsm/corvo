package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/ivangsm/corvo/internal/client"
	"github.com/ivangsm/corvo/internal/codeintel"
)

func codeToolManager() *codeintel.Manager {
	return codeintel.Default()
}

func toolCodeStatus(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	path, _, err := a.optionalString("path")
	if err != nil {
		return nil, err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			return nil, codeintelError("invalid_path", "resolve working directory: %v", cwdErr)
		}
		path = cwd
	}
	detections, err := codeToolManager().Status(path)
	if err != nil {
		return nil, err
	}
	if detections == nil {
		detections = []codeintel.Detection{}
	}
	return map[string]any{
		"path":      path,
		"cache_dir": codeToolManager().CacheDirPath(),
		"languages": detections,
	}, nil
}

func codeintelError(code, format string, args ...any) error {
	// Return a typed codeintel error so toolErrorResult preserves code/message.
	return &codeintel.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func toolCodeSymbols(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	path, _, err := a.optionalString("path")
	if err != nil {
		return nil, err
	}
	language, _, err := a.optionalString("language")
	if err != nil {
		return nil, err
	}
	query, _, err := a.optionalString("query")
	if err != nil {
		return nil, err
	}
	limit, hasLimit, err := a.optionalInt("limit")
	if err != nil {
		return nil, err
	}
	if hasLimit && limit < 1 {
		return nil, paramErrorf("limit must be at least 1")
	}
	path = strings.TrimSpace(path)
	query = strings.TrimSpace(query)
	language = strings.TrimSpace(language)
	if path != "" && query == "" {
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return codeToolManager().DocumentSymbols(ctx, path, language)
		}
	}
	if limit == 0 {
		limit = 50
	}
	return codeToolManager().WorkspaceSymbols(ctx, query, path, language, limit)
}

func toolCodeFindSymbol(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	query, err := a.requireString("query")
	if err != nil {
		return nil, err
	}
	path, _, err := a.optionalString("path")
	if err != nil {
		return nil, err
	}
	language, _, err := a.optionalString("language")
	if err != nil {
		return nil, err
	}
	limit, hasLimit, err := a.optionalInt("limit")
	if err != nil {
		return nil, err
	}
	if hasLimit && limit < 1 {
		return nil, paramErrorf("limit must be at least 1")
	}
	if limit == 0 {
		limit = 50
	}
	return codeToolManager().WorkspaceSymbols(ctx, query, path, language, limit)
}

func optionalPosition(a *argReader, path string) (*codeintel.Position, string, error) {
	line, hasLine, err := a.optionalInt("line")
	if err != nil {
		return nil, "", err
	}
	character, hasCharacter, err := a.optionalInt("character")
	if err != nil {
		return nil, "", err
	}
	symbol, _, err := a.optionalString("symbol")
	if err != nil {
		return nil, "", err
	}
	symbol = strings.TrimSpace(symbol)
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, "", codeintelError("invalid_argument", "path is required")
	}
	if hasLine != hasCharacter {
		return nil, "", codeintelError("invalid_argument", "line and character must be provided together")
	}
	if !hasLine && symbol == "" {
		return nil, "", codeintelError("invalid_argument", "provide line and character (1-based) or symbol name")
	}
	if hasLine {
		return &codeintel.Position{Line: line, Column: character}, symbol, nil
	}
	return nil, symbol, nil
}

func toolCodeReferences(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	path, err := a.requireString("path")
	if err != nil {
		return nil, err
	}
	pos, symbol, err := optionalPosition(a, path)
	if err != nil {
		return nil, err
	}
	// Require the path even for symbol resolution.
	path = strings.TrimSpace(path)
	includeDecl, hasInclude, err := a.optionalBool("include_declaration")
	if err != nil {
		return nil, err
	}
	if !hasInclude {
		includeDecl = true
	}
	return codeToolManager().References(ctx, path, symbol, pos, includeDecl)
}

func toolCodeDefinition(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	path, err := a.requireString("path")
	if err != nil {
		return nil, err
	}
	pos, symbol, err := optionalPosition(a, path)
	if err != nil {
		return nil, err
	}
	return codeToolManager().Definition(ctx, strings.TrimSpace(path), symbol, pos)
}

func toolCodeHover(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	path, err := a.requireString("path")
	if err != nil {
		return nil, err
	}
	pos, symbol, err := optionalPosition(a, path)
	if err != nil {
		return nil, err
	}
	return codeToolManager().Hover(ctx, strings.TrimSpace(path), symbol, pos)
}

func toolCodeDiagnostics(ctx context.Context, _ *client.Client, a *argReader) (any, error) {
	path, err := a.requireString("path")
	if err != nil {
		return nil, err
	}
	return codeToolManager().Diagnostics(ctx, strings.TrimSpace(path))
}

func isCodeintelError(err error) (*codeintel.Error, bool) {
	var target *codeintel.Error
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}
