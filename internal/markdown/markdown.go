package markdown

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
)

type Chunk struct {
	Content     string
	TotalLength int
	NextIndex   *int
	Version     string
}

// FromHTML converts the full document before checking its version and
// selecting the requested range. Positions count Unicode code points.
func FromHTML(html string, start, maxLength int, expectedVersion string) (Chunk, error) {
	var out Chunk
	if start < 0 || maxLength < 1 {
		return out, errors.New("invalid_input: invalid content range")
	}
	conv := converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(), table.NewTablePlugin()))
	md, err := conv.ConvertString(html)
	if err != nil {
		return out, errors.New("conversion_failed")
	}
	if strings.TrimSpace(md) == "" {
		return out, errors.New("empty_content")
	}
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(md)))
	if expectedVersion != "" && expectedVersion != version {
		return out, errors.New("content_changed: restart from index zero without content_version")
	}
	runes := []rune(md)
	if start >= len(runes) {
		return out, errors.New("invalid_input: start_index is outside the document")
	}
	end := start + min(len(runes)-start, maxLength)
	out = Chunk{Content: string(runes[start:end]), TotalLength: len(runes), Version: version}
	if end < len(runes) {
		out.NextIndex = &end
	}
	return out, nil
}
