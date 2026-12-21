package views

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"

	"ledger/web"
)

// assetVersion changes whenever any static file does. It goes on every static
// link because Cloudflare and browsers keep those files for hours.
var assetVersion = hashFiles(web.Static)

func hashFiles(files fs.FS) string {
	h := sha256.New()
	// WalkDir visits in name order, so the same files give the same hash.
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := files.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, _ = io.WriteString(h, path)
		_, err = io.Copy(h, f)
		return err
	})
	if err != nil {
		panic(err) // embedded files are always readable
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// asset is the link to a file under web/static.
func asset(path string) string {
	return "/static/" + path + "?v=" + assetVersion
}
