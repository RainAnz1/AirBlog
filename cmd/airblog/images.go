package main

import (
	"errors"
	"io"
	"net/http"
	"os"
)

const maxImageSize = 10 << 20

var errUnsupportedImage = errors.New("正文图片仅支持 JPEG、PNG、GIF 和 WebP")

// Check the stored bytes, never the filename or request's Content-Type.
// ReadAt leaves the file position untouched for ServeContent and range reads.
func imageContentType(file *os.File) (string, error) {
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	kind := http.DetectContentType(header[:n])
	switch kind {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return kind, nil
	default:
		return "", errUnsupportedImage
	}
}

func (a *app) validateImageUpload(id string) error {
	f, err := os.OpenInRoot(a.attachmentDir, id)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = imageContentType(f)
	return err
}

func (a *app) publicImage(w http.ResponseWriter, r *http.Request) {
	a.serveAttachment(w, r, attachmentAccess{inline: true})
}

func (a *app) adminImage(w http.ResponseWriter, r *http.Request) {
	a.serveAttachment(w, r, attachmentAccess{admin: true, inline: true})
}
