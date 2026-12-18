// Package notify sends push notifications through ntfy (https://ntfy.sh or a
// self-hosted server). Each user has a private, random topic; anyone who knows
// it can read it, so it is shown only on a signed-in page.
package notify

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Message struct {
	Title    string
	Body     string
	ClickURL string
	Priority string // min, low, default, high, urgent
	Tags     []string
}

type Sender interface {
	Send(ctx context.Context, topic string, m Message) error
}

type Ntfy struct {
	Server string
	http   *http.Client
}

func NewNtfy(server string) *Ntfy {
	if server == "" {
		server = "https://ntfy.sh"
	}
	return &Ntfy{Server: strings.TrimRight(server, "/"), http: &http.Client{Timeout: 10 * time.Second}}
}

func (n *Ntfy) Send(ctx context.Context, topic string, m Message) error {
	if topic == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.Server+"/"+topic, strings.NewReader(m.Body))
	if err != nil {
		return err
	}
	// Headers must be ASCII; the title is plain text we generate.
	req.Header.Set("Title", asciiOnly(m.Title))
	if m.ClickURL != "" {
		req.Header.Set("Click", m.ClickURL)
	}
	if m.Priority != "" {
		req.Header.Set("Priority", m.Priority)
	}
	if len(m.Tags) > 0 {
		req.Header.Set("Tags", strings.Join(m.Tags, ","))
	}
	resp, err := n.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("ntfy: HTTP %d", resp.StatusCode)
	}
	return nil
}

func asciiOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 32 && r < 127 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NewTopic returns a random, hard-to-guess topic name.
func NewTopic() string {
	b := make([]byte, 15)
	_, _ = rand.Read(b)
	return "tb-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}
