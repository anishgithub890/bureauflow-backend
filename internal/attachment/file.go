package attachment

import (
	"net/http"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"bureauflow/internal/platform/apperr"
)

const (
	maxSize       = 10 << 20
	maxNameLength = 200
)

// contentTypes are the allowed files by the ending of their name.
var contentTypes = map[string]string{
	".pdf": "application/pdf", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png",
}

func expectedType(fileName string) string { return contentTypes[strings.ToLower(path.Ext(fileName))] }

// actualType looks at the content only.
func actualType(content []byte) string { return http.DetectContentType(content) }

// parseName refuses names that could mislead the person who downloads the file.
func parseName(name string) (string, error) {
	refuse := func(message string) (string, error) {
		return "", apperr.Invalid(apperr.Field{Field: "file_name", Message: message})
	}
	name = strings.TrimSpace(name)
	isUnsafe := func(r rune) bool {
		// Characters that change the writing direction can make "exe.pdf" out of "fdp.exe".
		return r == '/' || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}
	switch {
	case !utf8.ValidString(name), strings.ContainsFunc(name, isUnsafe):
		return refuse("must not contain slashes or control characters")
	case utf8.RuneCountInString(name) > maxNameLength:
		return refuse("must have at most 200 characters")
	case expectedType(name) == "" || strings.TrimSuffix(name, path.Ext(name)) == "":
		return refuse("must be a PDF, JPEG or PNG file, ending in .pdf, .jpg, .jpeg or .png")
	}
	return name, nil
}

// uploadKey is where the browser puts a file.
func uploadKey(organizationID, objectKey uuid.UUID) string {
	return organizationID.String() + "/" + objectKey.String()
}

// cleanKey also names the content. If a file is replaced while it is being checked, the
// result of one check can therefore never overwrite that of another.
func cleanKey(organizationID, objectKey uuid.UUID, fingerprint string) string {
	return uploadKey(organizationID, objectKey) + "/" + fingerprint
}
