package integration

import (
	"archive/zip"
	"bytes"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/testutil"
)

func uploadAttachment(c *client, path, name string, payload []byte) response {
	c.t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	part, err := m.CreateFormFile("file", name)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := part.Write(payload); err != nil {
		c.t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		c.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+path, &body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("Origin", testutil.PublicOrigin)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return response{t: c.t, status: res.StatusCode, header: res.Header, body: data}
}

func TestAttachmentsPreserveFilesAndRequireRecordAccess(t *testing.T) {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Attachments.MaxBytes = 8192
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	filesField := addField(admin, table.ID, "Files", "attachment", nil)
	record := addRecords(admin, table, "With Files")[0]
	path := url("tables", table.ID.String(), "records", record.ID.String(), "fields", filesField.ID.String(), "attachments")

	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 640, 320))); err != nil {
		t.Fatal(err)
	}
	var imageFile, textFile api.Attachment
	uploaded := uploadAttachment(admin, path, "../photo.png", original.Bytes())
	uploaded.wantStatus(http.StatusCreated)
	uploaded.into(&imageFile)
	if imageFile.Name != "photo.png" || imageFile.ContentType != "image/png" || !imageFile.HasThumbnail {
		t.Fatalf("image metadata = %+v", imageFile)
	}
	uploaded = uploadAttachment(admin, path, "photo.png", []byte("ordinary text"))
	uploaded.wantStatus(http.StatusCreated)
	uploaded.into(&textFile)
	if textFile.ContentType != "text/plain" || textFile.HasThumbnail {
		t.Fatalf("text metadata = %+v", textFile)
	}
	uploadAttachment(admin, path, "html.png", []byte("<html><p>Hello</p></html>")).
		refused(http.StatusUnprocessableEntity, "not allowed")
	uploadAttachment(admin, path, "large.txt", bytes.Repeat([]byte("X"), 8193)).
		refused(http.StatusUnprocessableEntity, "at most 8192 bytes")
	uploadAttachment(s.browser(), path, "private.txt", []byte("anonymous")).
		wantStatus(http.StatusUnauthorized)

	thumbnail := admin.ok(http.MethodGet, path+"/"+imageFile.ID.String()+"?variant=thumbnail", nil, nil)
	thumb, err := png.Decode(bytes.NewReader(thumbnail.body))
	if err != nil || thumb.Bounds().Dx() != 320 || thumb.Bounds().Dy() != 160 {
		t.Fatalf("thumbnail dimensions or encoding failed: %v", err)
	}
	if thumbnail.header.Get("Content-Type") != "image/png" ||
		thumbnail.header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(thumbnail.header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("thumbnail headers = %+v", thumbnail.header)
	}
	textPath := path + "/" + textFile.ID.String()
	admin.send(http.MethodGet, textPath+"?variant=preview", nil).
		refused(http.StatusUnprocessableEntity, "download only")
	admin.send(http.MethodGet, textPath, nil).wantStatus(http.StatusNotFound)

	issueTicket := func(body map[string]any) string {
		t.Helper()
		var ticket struct{ URL string }
		admin.ok(http.MethodPost, path+"/ticket", body, &ticket)
		return ticket.URL
	}
	singleURL := issueTicket(map[string]any{"attachmentId": imageFile.ID})
	file := admin.ok(http.MethodGet, singleURL, nil, nil)
	if !bytes.Equal(file.body, original.Bytes()) || !strings.HasPrefix(file.header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("original file bytes or headers changed: %d bytes", len(file.body))
	}
	stranger := s.stranger("other@example.org", "Other")
	stranger.send(http.MethodGet, singleURL, nil).wantStatus(http.StatusNotFound)
	stranger.send(http.MethodGet, path+"/"+imageFile.ID.String()+"?variant=preview", nil).wantStatus(http.StatusNotFound)

	zipURL := issueTicket(map[string]any{})
	download := admin.ok(http.MethodGet, zipURL, nil, nil)
	archive, err := zip.NewReader(bytes.NewReader(download.body), int64(len(download.body)))
	if err != nil || len(archive.File) != 2 || archive.File[0].Name != "photo.png" || archive.File[1].Name != "photo (2).png" {
		t.Fatalf("ZIP did not contain both distinct names: %v", err)
	}

	deleteRecords(admin, table.ID, record.ID)
	admin.send(http.MethodGet, singleURL, nil).wantStatus(http.StatusNotFound)
	restore(admin, trashItem(admin, ws.ID, "record", record.ID)).wantStatus(http.StatusOK)
	admin.send(http.MethodGet, singleURL, nil).wantStatus(http.StatusOK)
	admin.send(http.MethodDelete, path+"/"+imageFile.ID.String(), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodGet, singleURL, nil).wantStatus(http.StatusNotFound)
	var stored api.Record
	getRecord(admin, table.ID, record.ID).into(&stored)
	if values, ok := stored.Values[filesField.ID.String()].([]any); !ok || len(values) != 1 {
		t.Fatalf("stored record attachments = %#v", stored.Values)
	}
}
