package forge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// decodeFileContent decodes the JSON returned by GitHub's and Gitea's
// repository contents APIs into UTF-8 text. Files larger than MaxTextBytes
// are rejected so one tool call cannot flood an agent's context.
func decodeFileContent(data []byte, filePath string) (FileContent, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return FileContent{}, fmt.Errorf("%s is a directory, not a file", filePath)
	}
	var raw struct {
		Name     string `json:"name"`
		Path     string `json:"path"`
		SHA      string `json:"sha"`
		Size     int64  `json:"size"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		HTMLURL  string `json:"html_url"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return FileContent{}, fmt.Errorf("decode contents response: %w", err)
	}
	if raw.Size > MaxTextBytes {
		return FileContent{}, fmt.Errorf("%s is too large to read through MCP (%d bytes; limit %d bytes)", filePath, raw.Size, MaxTextBytes)
	}
	if raw.Encoding != "base64" || raw.Content == "" {
		return FileContent{}, fmt.Errorf("%s cannot be read as base64 text (encoding %q, size %d)", filePath, raw.Encoding, raw.Size)
	}
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, raw.Content)
	decoded, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return FileContent{}, fmt.Errorf("%s: decode base64 content: %w", filePath, err)
	}
	if len(decoded) > MaxTextBytes {
		return FileContent{}, fmt.Errorf("%s is too large to read through MCP (%d bytes; limit %d bytes)", filePath, len(decoded), MaxTextBytes)
	}
	if !utf8.Valid(decoded) {
		return FileContent{}, fmt.Errorf("%s is not valid UTF-8 text", filePath)
	}
	return FileContent{
		Path:     raw.Path,
		Name:     raw.Name,
		SHA:      raw.SHA,
		Size:     int64(len(decoded)),
		Encoding: "utf-8",
		Content:  string(decoded),
		HTMLURL:  raw.HTMLURL,
	}, nil
}
