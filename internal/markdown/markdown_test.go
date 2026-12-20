package markdown

import (
	"strings"
	"testing"
)

func TestFromHTML(t *testing.T) {
	html := `<h2>Example</h2><ul><li><a href='https://example.org'>link</a></li></ul><pre><code>var x = 1</code></pre><table><tr><th>Head</th></tr><tr><td>Cell</td></tr></table>`
	chunk, err := FromHTML(html, 0, 1000, "")
	if err != nil {
		t.Fatal(err)
	}
	md := chunk.Content
	for _, part := range []string{"## Example", "[link](https://example.org)", "```", "var x = 1", "|", "Cell"} {
		if !strings.Contains(md, part) {
			t.Errorf("missing %q in %q", part, md)
		}
	}
}

func TestChunkBoundaries(t *testing.T) {
	const html = "<p>記事🙂A</p>"
	first, err := FromHTML(html, 0, 3, "")
	if err != nil || first.Content != "記事🙂" || first.TotalLength != 4 || first.NextIndex == nil || *first.NextIndex != 3 {
		t.Fatalf("first chunk: %+v, %v", first, err)
	}
	last, err := FromHTML(html, *first.NextIndex, 1, first.Version)
	if err != nil || last.Content != "A" || last.NextIndex != nil || last.Version != first.Version {
		t.Fatalf("last chunk: %+v, %v", last, err)
	}
	for _, bounds := range [][2]int{{-1, 1}, {4, 1}, {0, 0}} {
		if _, err := FromHTML(html, bounds[0], bounds[1], first.Version); err == nil {
			t.Errorf("accepted invalid range %v", bounds)
		}
	}
}
