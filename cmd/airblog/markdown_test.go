package main

import (
	"strings"
	"testing"
)

func TestArticleSectionsAndImages(t *testing.T) {
	const source = "## **开始**\n\n![one](/assets/one.webp)\n\n" +
		"> ## Quoted\n\n~~~md\n## Code\n~~~\n\n### Detail\n\n" +
		"## [开始](https://example.org)\n\n## 开始 2\n\n" +
		"![two](/assets/two.webp)\n\n## &lt;script&gt;\n"
	article, err := renderMarkdown(source)
	sections := article.Sections
	want := []articleSection{
		{ID: "section-开始", Title: "开始"},
		{ID: "section-开始--2", Title: "开始"},
		{ID: "section-开始-2", Title: "开始 2"},
		{ID: "section-script", Title: "<script>"},
	}
	if err != nil || len(sections) != len(want) {
		t.Fatalf("unexpected sections: %+v, %v", sections, err)
	}
	html := string(article.Content)
	for i, section := range want {
		if sections[i] != section || strings.Count(html, `id="`+section.ID+`"`) != 1 {
			t.Fatalf("missing or duplicate target for %+v: %+v, %s", section, sections, html)
		}
	}
	if strings.Contains(html, "<script>") || strings.Count(html, `loading="lazy"`) != 1 ||
		strings.Index(html, `loading="lazy"`) < strings.Index(html, "/assets/two.webp") {
		t.Fatalf("unexpected article markup: %s", html)
	}
}

func TestContentsKeepsCodeLiteralAndBoundsNavigation(t *testing.T) {
	article, err := renderMarkdown("## Use `&lt;tag&gt;` &amp; text")
	if err != nil || len(article.Sections) != 1 || article.Sections[0].Title != "Use &lt;tag&gt; & text" {
		t.Fatalf("inline code should retain literal entities: %+v, %v", article.Sections, err)
	}
	article, err = renderMarkdown(strings.Repeat("## Part\n\n", 257) + "Last paragraph")
	body := string(article.Content)
	if err != nil || len(article.Sections) != 0 || strings.Count(body, "<h2") != 257 || !strings.Contains(body, "Last paragraph") {
		t.Fatalf("large article was truncated or received a partial index: %v", err)
	}
}

func TestMarkdownImport(t *testing.T) {
	limit := strings.Repeat("文", 150)
	longHeading := "# " + limit + "末\n\n正文"
	for _, tc := range []struct {
		name, source, title, slug, body string
	}{
		{"filename", "Plain text", "notes.v2", "", "Plain text"},
		{"heading", "\ufeff# Title\r\n\r\nFirst\r\nSecond", "Title", "", "First\nSecond"},
		{"same heading", "\ufeff---\r\ntitle: 标题\r\nslug: note\r\n---\r\n# 标题\r\n正文", "标题", "note", "正文"},
		{"different heading", "---\ntitle: Title\n---\n# Part one\nBody", "Title", "", "# Part one\nBody"},
		{"metadata only", "---\nslug: post\n---", "notes.v2", "post", ""},
		{"untitled backup", "---\nairblog_draft: true\ntitle: \"\"\n---\n# Heading\r\nBody", "", "", "# Heading\r\nBody"},
		{"custom field", "---\n# Comment\nauthor: Lin\n---\nBody", "notes.v2", "", "Body"},
		{"heading between rules", "---\n# 标题\n---\n正文", "notes.v2", "", "---\n# 标题\n---\n正文"},
		{"text between rules", "---\n摘录\n---\n正文", "notes.v2", "", "---\n摘录\n---\n正文"},
		{"blank between rules", "---\r\n  \r\n---\r\nBody", "notes.v2", "", "---\n  \n---\nBody"},
		{"opening rule", "---\n\n正文 https://example.org", "notes.v2", "", "---\n\n正文 https://example.org"},
		{"block title", "---\ntitle: |\n  标题\nslug: ' Note-中文 '\n---\n正文", "标题", "note-中文", "正文"},
		{"full title", "# " + limit + "\n正文", limit, "", "正文"},
		{"long heading", longHeading, "notes.v2", "", longHeading},
		{"empty heading", "#   \nBody", "notes.v2", "", "#   \nBody"},
		{"line break in heading", "# A\rB\nBody", "notes.v2", "", "# A\rB\nBody"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := parseMarkdown("notes.v2.MARKDOWN", tc.source)
			if err != nil || input.Title != tc.title || input.Slug != tc.slug || input.Markdown != tc.body {
				t.Fatalf("unexpected import: %+v, %v", input, err)
			}
		})
	}
}

func TestDraftBackupRestoresTheEditorBody(t *testing.T) {
	const body = "\n# 标题\n\n正文\n"
	const header = "---\nairblog_draft: true\ntitle: \"标题\"\nslug: \"not ready\"\n---\n"
	input, err := parseMarkdown("draft.md", header+body)
	if err != nil || input.Title != "标题" || input.Slug != "not ready" || input.Markdown != body {
		t.Fatalf("editor backup changed during import: %+v, %v", input, err)
	}
	if _, err := preparePost(input); err == nil {
		t.Fatal("a restored draft must still pass normal slug validation before saving")
	}
}

func TestMarkdownImportMetadata(t *testing.T) {
	for _, tc := range []struct{ header, field string }{
		{"title: |\n  First\n  Second", "title"},
		{"title: \"First\\rSecond\"", "title"},
		{"title: " + strings.Repeat("文", 151), "title"},
		{"slug: bad--slug", "slug"},
		{"slug: folder/page", "slug"},
		{"slug: " + strings.Repeat("文", 101), "slug"},
	} {
		_, err := parseMarkdown("note.md", "---\n"+tc.header+"\n---\nBody")
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("expected a %s error for %q, got %v", tc.field, tc.header, err)
		}
	}
}

func TestMarkdownImportFilenameFallback(t *testing.T) {
	for _, tc := range []struct{ filename, title string }{
		{strings.Repeat("x", 148) + "雨天日志.md", strings.Repeat("x", 148) + "雨…"},
		{"first\nsecond.md", "未命名文章"},
		{".md", "未命名文章"},
	} {
		input, err := parseMarkdown(tc.filename, "Body")
		if err != nil || input.Title != tc.title || input.Markdown != "Body" {
			t.Errorf("unexpected filename fallback for %q: %+v, %v", tc.filename, input, err)
		}
	}
}

func TestMarkdownFileLimits(t *testing.T) {
	body := strings.Repeat("x", maxMarkdown)
	const header = "---\ntitle: \"草稿\"\nslug: \"draft\"\n---\n"
	input, err := parseMarkdown("draft.md", header+body)
	if err != nil || input.Title != "草稿" || input.Slug != "draft" || input.Markdown != body {
		t.Fatalf("full-size draft with metadata: %v", err)
	}
	if _, err := parseMarkdown("draft.md", body); err != nil {
		t.Fatalf("full-size plain Markdown: %v", err)
	}
	for name, source := range map[string]string{
		"BOM only":           "\ufeff",
		"BOM and whitespace": "\ufeff \r\n\t",
		"invalid UTF-8":      "\xff",
		"unclosed metadata":  "---\ntitle: draft",
		"unclosed custom":    "---\n# Comment\nauthor: Lin\nBody",
		"invalid metadata":   "---\ntitle: [\n---\nBody",
		"large plain file":   "# Title\n" + body,
		"large ruled body":   "---\n# Title\n---\n" + body,
		"large body":         header + body + "x",
		"large CRLF body":    header + body[1:] + "\r\n",
		"large file":         "---\n# " + strings.Repeat("x", maxMarkdownFile-maxMarkdown) + "\n---\n" + body,
	} {
		if _, err := parseMarkdown("draft.md", source); err == nil {
			t.Errorf("%s should be rejected", name)
		}
	}
}
