// Package desk links to the feedback app. It seals who is asking with a secret
// shared with desk, matching desk's internal/sender; change both together.
package desk

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"
)

const purposeEnter = "enter"

// Identity is who is sending.
type Identity struct {
	Email   string    `json:"email"`
	Name    string    `json:"name,omitempty"`
	Page    string    `json:"page,omitempty"`
	Expires time.Time `json:"exp"`
}

func gcm(secret string) (cipher.AEAD, error) {
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seal makes a token.
func seal(secret, purpose string, id Identity) (string, error) {
	aead, err := gcm(secret)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(id)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, []byte(purpose))), nil
}

// Link is where the Feedback button sends a signed-in user.
type Link struct{ URL, ProjectID, Secret string }

// FromEnv reads DESK_URL, DESK_PROJECT_ID and DESK_SECRET. It returns nil, so
// the button is hidden, unless all three are set and the URL is https.
func FromEnv() *Link {
	l := &Link{strings.TrimRight(os.Getenv("DESK_URL"), "/"), os.Getenv("DESK_PROJECT_ID"), os.Getenv("DESK_SECRET")}
	u, err := url.Parse(l.URL)
	if l.ProjectID == "" || l.Secret == "" || err != nil || u.Host == "" || u.Scheme != "https" {
		if l.URL != "" || l.ProjectID != "" || l.Secret != "" {
			slog.Warn("feedback is off: DESK_URL (https), DESK_PROJECT_ID and DESK_SECRET must all be set")
		}
		return nil
	}
	return l
}

// Enter is a link that works for two minutes.
func (l *Link) Enter(email, page string, now time.Time) (string, error) {
	token, err := seal(l.Secret, purposeEnter, Identity{Email: email, Page: page, Expires: now.Add(2 * time.Minute)})
	if err != nil {
		return "", err
	}
	return l.URL + "/f/" + url.PathEscape(l.ProjectID) + "/enter?t=" + token, nil
}
