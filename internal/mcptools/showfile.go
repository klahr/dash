package mcptools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ShowImageTool is what the chat calls to show the user an image file it
// made: the image shows in its reply.
const ShowImageTool = "show_image"

// ShowFileTool is what the chat calls to show the user any file it may
// (FileTypes): an image shows in its reply, another file as a chip under it.
const ShowFileTool = "show_file"

// MaxImage is the largest file show_image shows.
const MaxImage = 10 << 20

// MaxFile is the largest file show_file shows: as large as an upload.
const MaxFile = 20 << 20

// File is a file show_image or show_file read, to show in the chat's reply.
type File struct {
	Name string `json:"name"` // the file's base name
	Type string `json:"type"` // its media type
	Data []byte `json:"data"`
}

// ImageTypes are the kinds of image show_image shows, by extension; a diff
// in the web app shows the same kinds (api's diffImageType).
var ImageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
}

// FileTypes are the kinds of file show_file shows, by extension; a chat's
// uploads take the same kinds (api's uploadType).
var FileTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
	".pdf": "application/pdf", ".txt": "text/plain", ".md": "text/markdown", ".log": "text/plain",
	".json": "application/json", ".csv": "text/csv",
}

// ReadImage reads the image file at path, an absolute path on this
// computer: a regular file of at most MaxImage bytes, named like a PNG,
// JPEG, GIF, WebP or SVG image and holding one.
func ReadImage(path string) (File, error) {
	return readShown(path, ImageTypes, MaxImage, "images",
		"isn't an image Dash shows: write a .png, .jpg, .gif, .webp or .svg file")
}

// ReadFile reads the file at path, an absolute path on this computer: a
// regular file of at most MaxFile bytes, named like one of FileTypes and
// holding one (see CheckFile).
func ReadFile(path string) (File, error) {
	return readShown(path, FileTypes, MaxFile, "files",
		"isn't a file Dash shows: write an image (.png, .jpg, .gif, .webp, .svg), a .pdf or a text file (.txt, .md, .log, .json, .csv)")
}

// ReadShown reads the file a call of tool (ShowImageTool or ShowFileTool)
// shows.
func ReadShown(tool, path string) (File, error) {
	if tool == ShowFileTool {
		return ReadFile(path)
	}
	return ReadImage(path)
}

// readShown reads path for show_image or show_file: a file of one of
// types, of at most max bytes (things names them in errors), holding what
// its name says. notType ends the error for a name of another type.
func readShown(path string, types map[string]string, max int64, things, notType string) (File, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return File{}, errors.New("path is required")
	}
	if !filepath.IsAbs(path) {
		return File{}, fmt.Errorf("%s isn't an absolute path: pass the file's full path", path)
	}
	name := filepath.Base(path)
	typ, ok := types[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return File{}, fmt.Errorf("%s %s", name, notType)
	}
	// Stat before opening: opening a named pipe for reading blocks until
	// something writes to it.
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return File{}, fmt.Errorf("there is no file %s", path)
	}
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s isn't a file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, fmt.Errorf("there is no file %s", path)
		}
		return File{}, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s isn't a file", path)
	}
	if info.Size() > max {
		return File{}, fmt.Errorf("%s is %.1f MB; %s can be at most %d MB", name, float64(info.Size())/(1<<20), things, max>>20)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return File{}, err
	}
	if int64(len(data)) > max {
		return File{}, fmt.Errorf("%s is over %d MB; %s can be at most %d MB", name, max>>20, things, max>>20)
	}
	if len(data) == 0 {
		return File{}, fmt.Errorf("%s is empty", path)
	}
	if err := checkContent(name, typ, data); err != nil {
		return File{}, err
	}
	return File{Name: name, Type: typ, Data: data}, nil
}

// CheckFile reports whether data, a file named name, is a file show_file
// shows: of one of FileTypes, at most MaxFile bytes, and holding what its
// name says. It answers the file's media type.
func CheckFile(name string, data []byte) (string, error) {
	typ, ok := FileTypes[strings.ToLower(filepath.Ext(name))]
	if !ok {
		return "", fmt.Errorf("%s isn't a file Dash shows", name)
	}
	if len(data) > MaxFile {
		return "", fmt.Errorf("%s is over %d MB", name, MaxFile>>20)
	}
	return typ, checkContent(name, typ, data)
}

// checkContent reports whether data holds a file of type typ, as its
// name says: an image by its magic bytes (an SVG: UTF-8 text with an <svg
// element), a PDF by its %PDF- header, and text as valid UTF-8.
func checkContent(name, typ string, data []byte) error {
	var ok bool
	switch {
	case typ == "image/svg+xml":
		ok = utf8.Valid(data) && bytes.Contains(bytes.ToLower(data), []byte("<svg"))
	case strings.HasPrefix(typ, "image/"):
		ok = http.DetectContentType(data) == typ
	case typ == "application/pdf":
		ok = bytes.HasPrefix(data, []byte("%PDF-"))
	default: // text/*, application/json
		ok = utf8.Valid(data)
	}
	if ok {
		return nil
	}
	ext := strings.ToUpper(strings.TrimPrefix(filepath.Ext(name), "."))
	switch {
	case strings.HasPrefix(typ, "image/"):
		return fmt.Errorf("%s doesn't hold the %s image its name says", name, ext)
	case typ == "application/pdf":
		return fmt.Errorf("%s doesn't hold a PDF: it doesn't start with %%PDF-", name)
	default:
		return fmt.Errorf("%s isn't text: a %s file must be UTF-8", name, ext)
	}
}

// ShowImage returns show_image. It only checks and reads the file: the
// chat (see agent's chat streams) reads it again from the tool call that
// worked and sends it with the reply.
func ShowImage() Tool {
	return Tool{ShowImageTool,
		"Show the user an image file you made (a chart, a diagram, a screenshot): it shows in your reply in the chat, " +
			"and the user can click it to see it full size. The file must be on this computer: a PNG, JPEG, GIF, WebP or SVG image " +
			fmt.Sprintf("of at most %d MB. For a simple drawing, a ```svg code block in your reply shows as a picture too, without a file. ", MaxImage>>20) +
			"To show a PDF or a text file, use " + ShowFileTool + ".",
		[]Param{{"path", "string", "The image file's absolute path, e.g. /tmp/chart.png.", true}},
		func(a Args) (any, error) {
			img, err := ReadImage(a.Str("path"))
			if err != nil {
				return nil, err
			}
			return fmt.Sprintf("The user sees %s in your reply. Don't open it in another viewer.", img.Name), nil
		}}
}

// ShowFile returns show_file, which shows any of FileTypes as show_image
// shows an image.
func ShowFile() Tool {
	return Tool{ShowFileTool,
		"Show the user a file you made or found (a report, a PDF, a log, data): an image shows in your reply in the chat, " +
			"another file as a chip under it that the user can click to read it. The file must be on this computer: " +
			"an image (PNG, JPEG, GIF, WebP, SVG), a PDF, or a UTF-8 text file (.txt, .md, .log, .json, .csv), " +
			fmt.Sprintf("of at most %d MB.", MaxFile>>20),
		[]Param{{"path", "string", "The file's absolute path, e.g. /tmp/report.pdf.", true}},
		func(a Args) (any, error) {
			f, err := ReadFile(a.Str("path"))
			if err != nil {
				return nil, err
			}
			return fmt.Sprintf("The user sees %s in your reply. Don't open it in another viewer.", f.Name), nil
		}}
}

// CallsTool reports whether body, an MCP request, calls the tool name.
func CallsTool(body []byte, name string) bool {
	var req Request
	if json.Unmarshal(body, &req) != nil || req.Method != "tools/call" {
		return false
	}
	var p struct {
		Name string `json:"name"`
	}
	return json.Unmarshal(req.Params, &p) == nil && p.Name == name
}
