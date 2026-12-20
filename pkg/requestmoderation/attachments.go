package requestmoderation

import (
	"encoding/base64"
	"io"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
)

// OpenAI's file-input limit is 50 MB in aggregate. Keep a separate bound for
// binary inputs: the text scan/review limits must not truncate base64 data.
const MaxAttachmentBytes = 50_000_000
const MaxAttachments = 32

// addAttachment recognizes source-protocol blocks without fetching URLs or
// forwarding provider-scoped file IDs with unrelated review credentials.
func (c *Content) addAttachment(role string, part gjson.Result) bool {
	a := Attachment{}
	raw, media := "", ""
	switch part.Get("type").String() {
	case "image_url":
		a.Kind, raw = "image", part.Get("image_url.url").String()
	case "input_image":
		a.Kind, raw = "image", part.Get("image_url").String()
	case "image", "document":
		a.Kind = "image"
		if part.Get("type").String() == "document" {
			a.Kind = "file"
		}
		raw, media = part.Get("source.data").String(), part.Get("source.media_type").String()
		if part.Get("source.type").String() == "url" {
			raw = part.Get("source.url").String()
		} else if part.Get("source.type").String() != "base64" {
			c.partial("attachments_or_blocks_not_scanned")
			return true
		}
		a.Name = part.Get("title").String()
	case "file":
		a.Kind, raw, a.Name = "file", part.Get("file.file_data").String(), part.Get("file.filename").String()
	case "input_file":
		a.Kind, raw, a.Name = "file", part.Get("file_data").String(), part.Get("filename").String()
		if raw == "" {
			raw = part.Get("file_url").String()
		}
	default:
		inline := part.Get("inlineData")
		if !inline.Exists() {
			inline = part.Get("inline_data")
		}
		if !inline.Exists() {
			return false
		}
		raw, media = inline.Get("data").String(), inline.Get("mimeType").String()
		if media == "" {
			media = inline.Get("mime_type").String()
		}
		a.Kind = "file"
		if strings.HasPrefix(media, "image/") {
			a.Kind = "image"
		}
	}
	if raw == "" {
		c.partial("attachment_unavailable")
		return true
	}
	count := 0
	for _, message := range c.Messages {
		if message.Attachment != nil {
			count++
		}
	}
	if count >= MaxAttachments || len(c.Messages) >= 2048 {
		c.partial("attachment_limit")
		return true
	}
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 8192 || u.Hostname() == "" || u.User != nil {
			c.partial("attachment_unavailable")
			return true
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		ip := net.ParseIP(host)
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
			c.partial("attachment_unavailable")
			return true
		}
		a.URL = raw
		if a.Name == "" {
			a.Name = path.Base(u.Path)
		}
		// The upstream fetches the URL; we cannot retain an immutable copy or
		// prove that a later human sees the same file. Never mark it complete.
		c.partial("remote_attachment_not_retained")
	} else {
		if strings.HasPrefix(raw, "data:") {
			header, data, ok := strings.Cut(raw, ",")
			if !ok || !strings.HasSuffix(header, ";base64") {
				c.partial("attachment_unavailable")
				return true
			}
			media = strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
			raw = data
		}
		remaining := MaxAttachmentBytes - c.Coverage.AttachmentBytes
		if len(raw) > base64.StdEncoding.EncodedLen(remaining) {
			c.partial("attachment_limit")
			return true
		}
		n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(raw)))
		if err != nil || n == 0 || n > int64(remaining) {
			c.partial("attachment_unavailable")
			return true
		}
		c.Coverage.AttachmentBytes += int(n)
		a.Data = raw
	}
	// Use a fixed MIME/extension table, independent of OS MIME registries.
	extensions := map[string]string{
		".pdf": "application/pdf", ".txt": "text/plain", ".md": "text/markdown",
		".csv": "text/csv", ".tsv": "text/tsv", ".json": "application/json",
		".html": "text/html", ".xml": "text/xml", ".py": "text/x-python",
		".js": "text/javascript", ".go": "text/x-go", ".rs": "text/x-rust",
		".doc": "application/msword", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		".ppt": "application/vnd.ms-powerpoint", ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		".xls": "application/vnd.ms-excel", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
	}
	if media == "" {
		media = extensions[strings.ToLower(path.Ext(a.Name))]
	}
	if a.Kind == "image" {
		if a.Data != "" && !slices.Contains([]string{"image/png", "image/jpeg", "image/webp", "image/gif"}, media) {
			c.partial("attachments_or_blocks_not_scanned")
			return true
		}
	} else {
		known := false
		for ext, mime := range extensions {
			if media == mime && !strings.HasPrefix(media, "image/") {
				known = true
				// Preserve a recognized extension for the provider's file parser.
				if extensions[strings.ToLower(path.Ext(a.Name))] != media {
					a.Name = "attachment" + ext
				}
				break
			}
		}
		if !known {
			c.partial("attachments_or_blocks_not_scanned")
			return true
		}
		// Non-PDF document images and spreadsheet rows may be omitted by the
		// provider's extraction. Treat these inputs as partial, even on success.
		if media != "application/pdf" && !strings.HasPrefix(media, "text/") && media != "application/json" {
			c.partial("document_coverage_incomplete")
		}
	}
	a.MediaType = media
	a.Name = prefix(path.Base(strings.ReplaceAll(a.Name, "\\", "/")), 200)
	if a.Data != "" {
		a.Data = "data:" + media + ";base64," + a.Data
	}
	c.Messages = append(c.Messages, Message{Index: len(c.Messages), Role: role, Attachment: &a})
	return true
}
