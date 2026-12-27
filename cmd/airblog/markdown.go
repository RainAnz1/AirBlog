package main

import (
	"bytes"
	"html"
	"html/template"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	"go.yaml.in/yaml/v3"
)

// Leave room for the editor's YAML header when exporting a full-size draft.
const maxMarkdownFile = maxMarkdown + (4 << 10)

var markdownRenderer = goldmark.New(goldmark.WithExtensions(extension.GFM))

func inlineImageID(destination string) (string, bool) {
	id, ok := strings.CutPrefix(destination, "/images/")
	if i := strings.IndexAny(id, "?#"); i >= 0 {
		id = id[:i]
	}
	return id, ok && attachmentID.MatchString(id)
}

// Only image nodes grant access. Paths in comments, code samples, ordinary
// links and external URLs must not keep a removed illustration public.
func inlineImages(markdown string) []string {
	ids := []string{}
	if !strings.Contains(markdown, "/images/") {
		return ids
	}
	doc := markdownRenderer.Parser().Parse(text.NewReader([]byte(markdown)))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if image, ok := node.(*ast.Image); entering && ok {
			if id, local := inlineImageID(string(image.Destination)); local {
				ids = append(ids, id)
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return ids
}

// Use the first prose paragraph and image in the bounded listing fragment.
// Keep these as ordinary strings so html/template escapes both independently.
func (p *post) summarize(wantCover bool) {
	source := []byte(p.Markdown)
	p.Markdown = ""
	doc := markdownRenderer.Parser().Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if p.Excerpt != "" && (!wantCover || p.Cover != "") {
			return ast.WalkStop, nil
		}
		switch n := node.(type) {
		case *ast.Paragraph:
			if p.Excerpt == "" {
				p.Excerpt = paragraphExcerpt(n, source)
			}
		case *ast.Image:
			if !wantCover || p.Cover != "" {
				return ast.WalkSkipChildren, nil
			}
			destination := string(n.Destination)
			_, inline := inlineImageID(destination)
			if u, err := url.Parse(destination); err == nil &&
				((u.Scheme == "https" && u.Host != "") || strings.HasPrefix(destination, "/assets/") || inline) {
				p.Cover = u.String()
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
}

func blockLabel(block ast.Node, source []byte) string {
	var out strings.Builder
	_ = ast.Walk(block, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if node.Kind() == ast.KindImage && block.Kind() == ast.KindParagraph {
				return ast.WalkSkipChildren, nil
			}
			appendInlineText(&out, node, source)
		}
		return ast.WalkContinue, nil
	})
	return strings.Join(strings.Fields(out.String()), " ")
}

func paragraphExcerpt(paragraph *ast.Paragraph, source []byte) string {
	line := blockLabel(paragraph, source)
	length := 0
	for offset := range line {
		if length == 140 {
			return line[:offset] + "…"
		}
		length++
	}
	return line
}

func appendInlineText(out *strings.Builder, node ast.Node, source []byte) {
	switch n := node.(type) {
	case *ast.Text:
		value := n.Value(source)
		if _, code := n.Parent().(*ast.CodeSpan); code || bytes.IndexByte(value, '&') < 0 {
			out.Write(value)
		} else {
			out.WriteString(html.UnescapeString(string(value)))
		}
		if n.SoftLineBreak() || n.HardLineBreak() {
			out.WriteByte(' ')
		}
	case *ast.String:
		out.WriteString(html.UnescapeString(string(n.Value)))
	case *ast.AutoLink:
		out.Write(n.Label(source))
	}
}

type articleSection struct {
	ID, Title string
}

type renderedArticle struct {
	Content     template.HTML
	Sections    []articleSection
	Description string
}

// Annotate the parsed tree once. Quoted headings and headings inside lists
// are part of their enclosing blocks, not sections of the article.
func prepareArticle(doc ast.Node, source []byte) renderedArticle {
	const maxSections = 256
	var article renderedArticle
	seen := make(map[string]int)
	var hasImage, tooManySections bool
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Paragraph:
			if article.Description == "" && n.Parent() == doc {
				article.Description = paragraphExcerpt(n, source)
			}
		case *ast.Image:
			if hasImage {
				n.SetAttributeString("loading", []byte("lazy"))
				n.SetAttributeString("decoding", []byte("async"))
			}
			hasImage = true
		case *ast.Heading:
			if n.Level != 2 || n.Parent() != doc || tooManySections {
				break
			}
			title := blockLabel(n, source)
			if title == "" {
				break
			}
			if len(article.Sections) == maxSections {
				tooManySections = true
				break
			}
			id := sectionID(title, seen)
			n.SetAttributeString("id", []byte(id))
			n.SetAttributeString("tabindex", []byte("-1"))
			article.Sections = append(article.Sections, articleSection{ID: id, Title: title})
		}
		return ast.WalkContinue, nil
	})
	// A generated document can contain thousands of tiny headings. Avoid
	// duplicating that tree in the navigation or presenting a partial index.
	if tooManySections {
		article.Sections = nil
	}
	return article
}

func sectionID(title string, seen map[string]int) string {
	base := makeSlug(title)
	if base == "" {
		base = "part"
	}
	seen[base]++
	id := "section-" + base
	if seen[base] > 1 {
		// makeSlug never emits double hyphens, even for titles like "Setup 2".
		id += "--" + strconv.Itoa(seen[base])
	}
	return id
}

func renderMarkdown(markdown string) (renderedArticle, error) {
	source := []byte(markdown)
	doc := markdownRenderer.Parser().Parse(text.NewReader(source))
	article := prepareArticle(doc, source)
	var body bytes.Buffer
	if err := markdownRenderer.Renderer().Render(&body, source, doc); err != nil {
		return renderedArticle{}, err
	}
	// Goldmark leaves raw HTML and unsafe URLs disabled.
	article.Content = template.HTML(body.String())
	return article, nil
}

// A horizontal rule can open an ordinary article. YAML treats Markdown
// headings as comments, so don't consume a block of just headings and blanks.
func markdownHeader(text string) (header, body string, err error) {
	first, rest, _ := strings.Cut(text, "\n")
	if first != "---" && first != "---\r" {
		return "", text, nil
	}
	var hasKey bool
	end := 0
	for line := range strings.Lines(rest) {
		if line == "---\n" || line == "---\r\n" || line == "---" {
			if !hasKey {
				return "", text, nil
			}
			return rest[:end], rest[end+len(line):], nil
		}
		value := strings.TrimSpace(line)
		if value != "" && !strings.HasPrefix(value, "#") {
			// A URL in the body alone doesn't indicate an unclosed mapping.
			hasKey = hasKey || strings.HasPrefix(value, "{") || strings.HasSuffix(value, ":") ||
				strings.Contains(value, ": ") || strings.Contains(value, ":\t")
		}
		end += len(line)
	}
	if hasKey {
		return "", "", validationError("Markdown 文件的 YAML 元数据缺少结束分隔线")
	}
	return "", text, nil
}

func parseMarkdown(filename, text string) (postInput, error) {
	var input postInput
	ext := strings.ToLower(filepath.Ext(filename))
	if ext != ".md" && ext != ".markdown" {
		return input, validationError("请选择 .md 或 .markdown 文件")
	}
	size := len(text)
	if size > maxMarkdownFile {
		return input, validationError("Markdown 正文不能超过 512 KiB，含 YAML 元数据的文件不能超过 516 KiB")
	}
	text = strings.TrimPrefix(text, "\ufeff")
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return input, validationError("请选择非空的 UTF-8 Markdown 文件")
	}
	var metadata struct {
		Title, Slug string
		Backup      bool `yaml:"airblog_draft"`
	}
	header, text, err := markdownHeader(text)
	if err != nil {
		return input, err
	}
	if header != "" {
		if err := yaml.Unmarshal([]byte(header), &metadata); err != nil {
			return input, validationError("无法解析 Markdown 文件的 YAML 元数据")
		}
		input.Title = strings.TrimSpace(metadata.Title)
		if metadata.Backup {
			input.Title = editableTitle(input.Title)
		}
		if input.Title != "" && !validSingleLine(input.Title, 150) {
			return input, validationError("YAML 的 title 需为单行文字，最多 150 个字符")
		}
		input.Slug = strings.ToLower(strings.TrimSpace(metadata.Slug))
		// A failed save may be precisely what prompted the backup. Let the
		// author correct a bad slug in the editor. Saving still validates it.
		if input.Slug != "" && !validSlug(input.Slug) && !(metadata.Backup && validSingleLine(input.Slug, 100)) {
			return input, validationError("YAML 的 slug 最多 100 个字符，只能使用文字、数字及其间的单个连字符")
		}
		size = len(text)
	}
	// Check bytes before normalizing line endings or removing a title heading.
	if size > maxMarkdown {
		return input, validationError("Markdown 正文不能超过 512 KiB")
	}
	// AirBlog already supplied the title and body separately. Preserve the
	// original body, including CRLF and a leading heading, even for untitled drafts.
	if metadata.Backup {
		input.Markdown = text
		return input, nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	first, rest, _ := strings.Cut(strings.TrimLeft(text, "\n"), "\n")
	if heading, ok := strings.CutPrefix(first, "# "); ok {
		heading = strings.TrimSpace(heading)
		if validSingleLine(heading, 150) && (input.Title == "" || input.Title == heading) {
			input.Title = heading
			text = strings.TrimLeft(rest, "\n")
		}
	}
	if input.Title == "" {
		// Shorten only the suggested filename, never a heading from the document.
		input.Title = strings.TrimSpace(strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename)))
		if utf8.RuneCountInString(input.Title) > 150 {
			input.Title = string([]rune(input.Title)[:149]) + "…"
		}
		if !validSingleLine(input.Title, 150) {
			input.Title = "未命名文章"
		}
	}
	input.Markdown = text
	return input, nil
}
