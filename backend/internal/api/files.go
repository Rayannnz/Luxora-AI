package api

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"luxora/backend/internal/gmail"
)

// Limits of the files a person attaches to one email. The web app checks the same ones
// (new-thread-form.ts), so that a person hears of them before the upload.
const (
	maxFiles     = 10
	maxFileBytes = 20 << 20 // of all files together
	// maxBodyWithFiles leaves room for the form around them. The web app takes no more either.
	maxBodyWithFiles = 25 << 20
)

const (
	tooManyFiles  = "Attach at most 10 files. Remove some and try again."
	filesTooLarge = "The files may be 20 MB in all. Remove some and try again."
)

func hasFiles(r *http.Request) bool {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && kind == formWithFiles
}

// readWithFiles reads a request that can come with files: the JSON alone, or a form with the
// JSON in the part "request" and each file in a part "files". refused is the sentence for the
// person when there are too many files or they are too large. The errors never quote the body.
//
// The parts are read one by one, in memory. The standard library's ParseMultipartForm would
// write large files to the disk, where nothing encrypts them.
func readWithFiles(r *http.Request, into any) (files []gmail.File, refused string, err error) {
	if !hasFiles(r) {
		return nil, "", readBody(r, into)
	}
	form, err := r.MultipartReader()
	if err != nil {
		return nil, "", errUnreadable
	}
	// Whatever is wrong with the files, the rest of the request is still read, so that the web
	// app gets the answer and not a closed connection.
	defer func() { _, _ = io.Copy(io.Discard, r.Body) }()
	understood, size := false, 0
	for {
		part, err := form.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return failedPart(err, understood)
		}
		switch part.FormName() {
		case "request":
			if understood {
				return nil, "", errUnreadable
			}
			if err := readJSON(io.LimitReader(part, maxBodyBytes), into); err != nil {
				return nil, "", err
			}
			understood = true
		case "files":
			if len(files) == maxFiles {
				return nil, tooManyFiles, notUnderstood(understood)
			}
			content, err := io.ReadAll(io.LimitReader(part, int64(maxFileBytes-size)+1))
			if err != nil {
				return failedPart(err, understood)
			}
			if size += len(content); size > maxFileBytes {
				return nil, filesTooLarge, notUnderstood(understood)
			}
			files = append(files, gmail.File{Name: gmail.FileName(part.FileName()), ContentType: gmail.FileType(part.Header.Get("Content-Type")), Content: content})
		default:
			return nil, "", errUnreadable
		}
	}
	return files, "", notUnderstood(understood)
}

func failedPart(err error, understood bool) ([]gmail.File, string, error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, filesTooLarge, notUnderstood(understood)
	}
	return nil, "", errUnreadable
}

// notUnderstood refuses a form whose JSON did not come, or did not come first.
func notUnderstood(understood bool) error {
	if !understood {
		return errUnreadable
	}
	return nil
}

// named says which files there are, for the audit log: their names and sizes, never more.
func named(files []gmail.File) string {
	if len(files) == 0 {
		return ""
	}
	var list []string
	for _, f := range files {
		list = append(list, fmt.Sprintf("%s (%s)", oneLine(f.Name), fileSize(len(f.Content))))
	}
	return ", with " + plural(len(files), "file") + ": " + strings.Join(list, ", ")
}

func fileSize(n int) string {
	switch {
	case n < 1<<10:
		return plural(n, "byte")
	case n < 1<<20:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}
