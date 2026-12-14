package main

import (
	"bytes"
	"html/template"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"go.yaml.in/yaml/v3"
)

var markdownRenderer = goldmark.New(goldmark.WithExtensions(extension.GFM))

func renderMarkdown(source string) (template.HTML, error) {
	var html bytes.Buffer
	if err := markdownRenderer.Convert([]byte(source), &html); err != nil {
		return "", err
	}
	// Goldmark leaves raw HTML and unsafe URLs disabled.
	return template.HTML(html.String()), nil
}

func parseMarkdown(filename, text string) (postInput, error) {
	var input postInput
	ext := strings.ToLower(filepath.Ext(filename))
	if ext != ".md" && ext != ".markdown" {
		return input, validationError("请选择 .md 或 .markdown 文件")
	}
	if len(text) > maxMarkdown || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return input, validationError("请选择非空的 UTF-8 Markdown 文件，大小不超过 512 KiB")
	}
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if lines[0] == "---" {
		end := 1
		for end < len(lines) && lines[end] != "---" {
			end++
		}
		if end == len(lines) {
			return input, validationError("Markdown 文件的 YAML 元数据缺少结束分隔线")
		}
		var metadata struct{ Title, Slug string }
		if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &metadata); err != nil {
			return input, validationError("无法解析 Markdown 文件的 YAML 元数据")
		}
		input.Title, input.Slug = metadata.Title, metadata.Slug
		text = strings.Join(lines[end+1:], "\n")
	}
	first, rest, _ := strings.Cut(strings.TrimLeft(text, "\n"), "\n")
	if heading, ok := strings.CutPrefix(first, "# "); ok {
		heading = strings.TrimSpace(heading)
		if input.Title == "" || input.Title == heading {
			input.Title = heading
			text = strings.TrimLeft(rest, "\n")
		}
	}
	if input.Title == "" {
		input.Title = filepath.Base(filename)
		input.Title = strings.TrimSuffix(input.Title, filepath.Ext(input.Title))
	}
	input.Markdown = text
	return input, nil
}
