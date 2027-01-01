package storagekit

import (
	"path"
	"strings"
	"unicode/utf8"
)

// NormalizeRoot returns "" for empty or "/" root, otherwise "prefix/".
func NormalizeRoot(root string) string {
	root = strings.TrimSpace(root)
	if root == "" || root == "/" {
		return ""
	}
	root = strings.TrimPrefix(root, "/")
	root = strings.TrimSuffix(root, "/")
	if root == "" {
		return ""
	}
	return root + "/"
}

// ValidateKey validates a user key and confines it to root, returning the
// backend-relative key (without the root prefix). Rejects empty keys, NUL,
// invalid UTF-8, >1024 bytes, "." / ".." segments and root escapes.
func ValidateKey(key, root string) (string, error) {
	if key == "" || len(key) > 1024 || strings.ContainsRune(key, 0) || !utf8.ValidString(key) {
		return "", NewError(InvalidArgument, "", "ValidateKey", "", errString("invalid key length, encoding or NUL"))
	}
	cleaned := strings.TrimLeft(key, "/")
	if cleaned == "" {
		return "", NewError(InvalidArgument, "", "ValidateKey", "", errString("empty key after slash normalization"))
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "." || seg == ".." {
			return "", NewError(InvalidArgument, "", "ValidateKey", "", errString("key contains . or .. path segment"))
		}
	}
	full := path.Clean(cleaned)
	normalizedRoot := NormalizeRoot(root)
	if normalizedRoot == "" {
		return full, nil
	}
	rootClean := strings.TrimSuffix(normalizedRoot, "/")
	if full == rootClean || !strings.HasPrefix(full, rootClean+"/") {
		return "", NewError(InvalidArgument, "", "ValidateKey", "", errString("key escapes root prefix"))
	}
	return strings.TrimPrefix(full, rootClean+"/"), nil
}

// UserKey maps a backend-relative path back to the user-visible key.
func UserKey(backendPath, root string) string {
	normalizedRoot := NormalizeRoot(root)
	if normalizedRoot == "" {
		return strings.TrimPrefix(backendPath, "/")
	}
	return strings.TrimSuffix(normalizedRoot, "/") + "/" + strings.TrimPrefix(backendPath, "/")
}
