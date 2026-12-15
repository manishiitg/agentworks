package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// bridgeFile is a binary file an MCP tool returned as an embedded resource (a PDF read from Slack, say).
type bridgeFile struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType"`
	Blob     string `json:"blob"`
}

const maxBridgeFileBytes = 25 << 20

var bridgeFileExtensions = map[string]string{
	"application/pdf": ".pdf", "text/plain": ".txt", "text/csv": ".csv", "application/json": ".json",
	"application/zip": ".zip", "image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
	"audio/mpeg": ".mp3", "video/mp4": ".mp4",
}

var bridgeFileSafeExt = regexp.MustCompile(`^\.[A-Za-z0-9]{1,8}$`)

// appendBridgeFiles saves each returned file under the session output folder and tells the agent where it is. Before
// this, a PDF a tool returned was dropped and the agent saw only the file's name and size.
func appendBridgeFiles(result *mcp.CallToolResult, files []bridgeFile, outputDir string) *mcp.CallToolResult {
	for i, f := range files {
		kind := strings.TrimSpace(f.MIMEType)
		if kind == "" {
			kind = "unknown type"
		}
		saved, err := persistBridgeFile(outputDir, f)
		if err != nil {
			result.Content = append(result.Content, mcp.TextContent{Type: "text", Text: fmt.Sprintf("File %d (%s) could not be saved: %v", i+1, kind, err)})
			continue
		}
		result.Content = append(result.Content, mcp.TextContent{Type: "text", Text: fmt.Sprintf("File %d (%s) saved to: %s\nOpen this exact file with your file tools to read it.", i+1, kind, saved)})
	}
	return result
}

func persistBridgeFile(outputDir string, f bridgeFile) (string, error) {
	if len(f.Blob) > base64.StdEncoding.EncodedLen(maxBridgeFileBytes) {
		return "", fmt.Errorf("file exceeds the 25 MiB local-file limit")
	}
	data, err := base64.StdEncoding.DecodeString(f.Blob)
	if err != nil || len(data) == 0 {
		return "", fmt.Errorf("invalid or empty file data")
	}
	// Never build the path from the tool's text beyond a short, checked extension.
	ext, ok := bridgeFileExtensions[strings.ToLower(strings.TrimSpace(f.MIMEType))]
	if !ok {
		ext = strings.ToLower(path.Ext(strings.SplitN(f.URI, "?", 2)[0]))
		if !bridgeFileSafeExt.MatchString(ext) {
			ext = ".bin"
		}
	}
	if strings.TrimSpace(outputDir) == "" {
		return "", fmt.Errorf("session tool output directory is unavailable")
	}
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		return "", fmt.Errorf("create session tool output directory: %w", err)
	}
	file, err := os.CreateTemp(outputDir, "mcp-file-*"+ext)
	if err != nil {
		return "", fmt.Errorf("create file: %w", err)
	}
	name := file.Name()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return "", fmt.Errorf("write file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("close file: %w", err)
	}
	return name, nil
}
