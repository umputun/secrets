package email

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/umputun/secrets/v2/app/email/mocks"
)

func TestNewSender(t *testing.T) {
	t.Run("disabled returns error", func(t *testing.T) {
		sndr, err := NewSender(Config{Enabled: false, Branding: "Test Brand"})
		require.ErrorIs(t, err, ErrEmailDisabled)
		assert.Nil(t, sndr)
	})

	t.Run("enabled without host fails", func(t *testing.T) {
		_, err := NewSender(Config{Enabled: true, From: "test@example.com", Branding: "Test Brand"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "host is required")
	})

	t.Run("enabled without from fails", func(t *testing.T) {
		_, err := NewSender(Config{Enabled: true, Host: "smtp.example.com", Branding: "Test Brand"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "from address is required")
	})

	t.Run("enabled with valid config succeeds", func(t *testing.T) {
		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			Port:     587,
			From:     "noreply@example.com",
			Branding: "Test Brand",
		})
		require.NoError(t, err)
		assert.NotNil(t, sndr)
	})

	t.Run("invalid template file fails", func(t *testing.T) {
		_, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     "noreply@example.com",
			Template: "/nonexistent/path/template.html",
			Branding: "Test Brand",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read email template")
	})

	t.Run("custom template file success", func(t *testing.T) {
		// create temp file with valid template
		tmpFile, err := os.CreateTemp("", "email_template_*.html")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		customTemplate := `<!DOCTYPE html><html><body>Custom: {{.Link}} from {{.From}}</body></html>`
		_, err = tmpFile.WriteString(customTemplate)
		require.NoError(t, err)
		require.NoError(t, tmpFile.Close())

		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     "noreply@example.com",
			Template: tmpFile.Name(),
			Branding: "Test Brand",
		})
		require.NoError(t, err)
		assert.NotNil(t, sndr)

		// verify custom template is used
		body, err := sndr.renderBody("https://example.com/msg", "Test User")
		require.NoError(t, err)
		assert.Contains(t, body, "Custom:")
		assert.Contains(t, body, "https://example.com/msg")
	})

	t.Run("invalid template syntax fails", func(t *testing.T) {
		tmpFile, err := os.CreateTemp("", "bad_template_*.html")
		require.NoError(t, err)
		defer os.Remove(tmpFile.Name())

		// template with invalid syntax
		_, err = tmpFile.WriteString(`{{.Invalid syntax {{}}`)
		require.NoError(t, err)
		require.NoError(t, tmpFile.Close())

		_, err = NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     "noreply@example.com",
			Template: tmpFile.Name(),
			Branding: "Test Brand",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to parse email template")
	})
}

func TestSender_renderBody(t *testing.T) {
	sndr, err := NewSender(Config{
		Enabled:     true,
		Host:        "smtp.example.com",
		From:        "noreply@example.com",
		Branding:    "Safe Secrets",
		BrandingURL: "https://safesecret.info",
	})
	require.NoError(t, err)

	body, err := sndr.renderBody("https://example.com/message/abc123", "John Doe")
	require.NoError(t, err)

	assert.Contains(t, body, "https://example.com/message/abc123")
	assert.Contains(t, body, "John Doe")
	assert.Contains(t, body, "Safe Secrets")
	assert.Contains(t, body, "https://safesecret.info")
	assert.Contains(t, body, "View Secure Message")
}

func TestSender_extractEmail(t *testing.T) {
	sndr := &Sender{}

	tests := []struct {
		name     string
		from     string
		expected string
	}{
		{"plain email", "test@example.com", "test@example.com"},
		{"with display name", `"John Doe" <john@example.com>`, "john@example.com"},
		{"angle brackets only", "<noreply@example.com>", "noreply@example.com"},
		{"name and email", "John <john@example.com>", "john@example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sndr.extractEmail(tt.from)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSender_computeDefaultFromName(t *testing.T) {
	tests := []struct {
		name     string
		from     string
		branding string
		expected string
	}{
		{"plain email returns branding", "test@example.com", "TestBrand", "TestBrand"},
		{"with display name returns it", `"John Doe" <john@example.com>`, "TestBrand", "John Doe"},
		{"name without quotes returns it", "John Doe <john@example.com>", "TestBrand", "John Doe"},
		{"angle brackets only returns branding", "<noreply@example.com>", "TestBrand", "TestBrand"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sndr := &Sender{cfg: Config{From: tt.from, Branding: tt.branding}}
			result := sndr.computeDefaultFromName()
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSender_buildFromAddress(t *testing.T) {
	tests := []struct {
		name        string
		configFrom  string
		displayName string
		expected    string
	}{
		{"empty display name uses config", "noreply@example.com", "", "noreply@example.com"},
		{"custom display name", "noreply@example.com", "My App", `"My App" <noreply@example.com>`},
		{"display name with config having display", `"Original" <noreply@example.com>`, "Custom", `"Custom" <noreply@example.com>`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sndr := &Sender{cfg: Config{From: tt.configFrom}}
			result := sndr.buildFromAddress(tt.displayName)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSender_buildMailtoDestination(t *testing.T) {
	sndr := &Sender{}

	t.Run("with subject and from", func(t *testing.T) {
		result := sndr.buildMailtoDestination("user@example.com", "Test Subject", `"Sender" <sender@example.com>`)
		assert.Contains(t, result, "mailto:user@example.com")
		assert.Contains(t, result, "subject=")
		assert.Contains(t, result, "from=")
	})

	t.Run("empty subject", func(t *testing.T) {
		result := sndr.buildMailtoDestination("user@example.com", "", `"Sender" <sender@example.com>`)
		assert.NotContains(t, result, "subject=")
		assert.Contains(t, result, "from=")
	})
}

func TestSender_Send_RecipientReachesSMTPAsTyped(t *testing.T) {
	// notify percent-decodes mailto recipients, so a literal %XX in a typed address changed the mailbox
	tbl := []struct {
		name, to string
	}{
		{name: "plus", to: "a+tag@example.com"},
		{name: "literal percent-encoded plus", to: "a%2Btag@example.com"},
		{name: "literal percent-encoded space", to: "a%20b@example.com"},
	}
	for _, tt := range tbl {
		t.Run(tt.name, func(t *testing.T) {
			port, rcpts := startFakeSMTP(t)
			sndr, err := NewSender(Config{Enabled: true, Host: "127.0.0.1", Port: port, From: "noreply@example.com",
				Timeout: 5 * time.Second})
			require.NoError(t, err)
			require.NoError(t, sndr.Send(context.Background(), Request{To: tt.to, Subject: "s", Link: "https://example.com/m/1"}))
			select {
			case got := <-rcpts:
				assert.Equal(t, "RCPT TO:<"+tt.to+">", got)
			case <-time.After(5 * time.Second):
				t.Fatal("no RCPT received")
			}
		})
	}
}

// startFakeSMTP accepts one SMTP session on a local port and reports its RCPT command lines
func startFakeSMTP(t *testing.T) (port int, rcpts <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	ch := make(chan string, 4)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		reply := func(s string) { _, _ = fmt.Fprintf(conn, "%s\r\n", s) }
		reply("220 fake")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch cmd := strings.ToUpper(line); {
			case strings.HasPrefix(cmd, "RCPT"):
				ch <- line
				reply("250 ok")
			case strings.HasPrefix(cmd, "DATA"):
				reply("354 go")
				for {
					if l, err := r.ReadString('\n'); err != nil || l == ".\r\n" {
						break
					}
				}
				reply("250 queued")
			case strings.HasPrefix(cmd, "QUIT"):
				reply("221 bye")
				return
			default:
				reply("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ch
}

func TestSender_GetDefaultFromName(t *testing.T) {
	t.Run("returns cached display name from config", func(t *testing.T) {
		sndr := &Sender{
			cfg:             Config{From: `"Safe Secrets" <noreply@example.com>`, Branding: "Fallback Brand"},
			defaultFromName: "Safe Secrets", // cached value
		}
		result := sndr.GetDefaultFromName()
		assert.Equal(t, "Safe Secrets", result)
	})

	t.Run("returns cached branding when no display name", func(t *testing.T) {
		sndr := &Sender{
			cfg:             Config{From: "noreply@example.com", Branding: "Fallback Brand"},
			defaultFromName: "Fallback Brand", // cached value
		}
		result := sndr.GetDefaultFromName()
		assert.Equal(t, "Fallback Brand", result)
	})

	t.Run("via NewSender caches correctly", func(t *testing.T) {
		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     `"Test App" <test@example.com>`,
			Branding: "Branding",
		})
		require.NoError(t, err)
		assert.Equal(t, "Test App", sndr.GetDefaultFromName())
	})
}

func TestDefaultEmailTemplate(t *testing.T) {
	// verify template contains expected placeholders and structure
	assert.Contains(t, defaultEmailTemplate, "{{.Link}}")
	assert.Contains(t, defaultEmailTemplate, "{{.From}}")
	assert.Contains(t, defaultEmailTemplate, "{{.Branding}}")
	assert.Contains(t, defaultEmailTemplate, "{{.BrandingURL}}")
	assert.Contains(t, defaultEmailTemplate, "View Secure Message")
	assert.Contains(t, defaultEmailTemplate, "<!DOCTYPE html>")
}

func TestIsValidEmail(t *testing.T) {
	tests := []struct {
		name  string
		email string
		valid bool
	}{
		{"valid simple email", "user@example.com", true},
		{"valid with subdomain", "user@mail.example.com", true},
		{"valid with plus", "user+tag@example.com", true},
		{"invalid no at", "userexample.com", false},
		{"invalid no domain", "user@", false},
		{"invalid no local", "@example.com", false},
		{"invalid double at", "user@@example.com", false},
		{"invalid trailing dot", "user@example.", false},
		{"invalid with display name", "John Doe <john@example.com>", false},
		{"invalid empty", "", false},
		{"invalid spaces", "user @example.com", false},
		{"invalid mailto params in domain", "victim@example.com?from=ceo%40corp.com&subject=x&y=", false},
		{"invalid question mark in local part", "a?b@example.com", false},
		{"invalid fragment", "victim@example.com#x", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsValidEmail(tt.email)
			assert.Equal(t, tt.valid, result)
		})
	}
}

func TestSender_Send(t *testing.T) {
	t.Run("success sends email with correct parameters", func(t *testing.T) {
		mockNotifier := &mocks.NotifierMock{
			SendFunc: func(_ context.Context, _, _ string) error { return nil },
		}

		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     "noreply@example.com",
			Branding: "Test Brand",
			Notifier: mockNotifier,
		})
		require.NoError(t, err)

		req := Request{
			To:       "recipient@example.com",
			Subject:  "Test Subject",
			FromName: "Sender Name",
			Link:     "https://example.com/message/abc123",
		}
		err = sndr.Send(context.Background(), req)
		require.NoError(t, err)

		// verify notifier was called once
		calls := mockNotifier.SendCalls()
		require.Len(t, calls, 1)

		// verify destination contains recipient email
		assert.Contains(t, calls[0].Destination, "mailto:recipient@example.com")
		assert.Contains(t, calls[0].Destination, "subject=")
		assert.Contains(t, calls[0].Destination, "from=")

		// verify body contains link and from name
		assert.Contains(t, calls[0].Text, "https://example.com/message/abc123")
		assert.Contains(t, calls[0].Text, "Sender Name")
		assert.Contains(t, calls[0].Text, "Test Brand")
	})

	t.Run("notifier error is propagated", func(t *testing.T) {
		mockNotifier := &mocks.NotifierMock{
			SendFunc: func(_ context.Context, _, _ string) error { return errors.New("smtp connection failed") },
		}

		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     "noreply@example.com",
			Branding: "Test Brand",
			Notifier: mockNotifier,
		})
		require.NoError(t, err)

		req := Request{To: "recipient@example.com", Subject: "Test", FromName: "Test", Link: "https://example.com/message/abc"}
		err = sndr.Send(context.Background(), req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to send email")
		assert.Contains(t, err.Error(), "smtp connection failed")
	})

	t.Run("empty from name uses config default", func(t *testing.T) {
		mockNotifier := &mocks.NotifierMock{
			SendFunc: func(_ context.Context, _, _ string) error { return nil },
		}

		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     `"Default Sender" <noreply@example.com>`,
			Branding: "Fallback Brand",
			Notifier: mockNotifier,
		})
		require.NoError(t, err)

		req := Request{To: "recipient@example.com", Subject: "Test", FromName: "", Link: "https://example.com/message/abc"}
		err = sndr.Send(context.Background(), req)
		require.NoError(t, err)

		calls := mockNotifier.SendCalls()
		require.Len(t, calls, 1)
		// when FromName is empty, buildFromAddress uses original From config including display name
		assert.Contains(t, calls[0].Destination, "Default+Sender")        // URL-encoded display name
		assert.Contains(t, calls[0].Destination, "noreply%40example.com") // URL-encoded email
	})

	t.Run("context cancellation is propagated", func(t *testing.T) {
		mockNotifier := &mocks.NotifierMock{
			SendFunc: func(ctx context.Context, _, _ string) error {
				return ctx.Err() // return context error if canceled
			},
		}

		sndr, err := NewSender(Config{
			Enabled:  true,
			Host:     "smtp.example.com",
			From:     "noreply@example.com",
			Branding: "Test Brand",
			Notifier: mockNotifier,
		})
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // cancel immediately

		req := Request{To: "recipient@example.com", Subject: "Test", FromName: "Test", Link: "https://example.com/message/abc"}
		err = sndr.Send(ctx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "context canceled")
	})
}

func TestMaskEmail(t *testing.T) {
	tests := []struct {
		input, expected string
	}{
		{"user@example.com", "u***@example.com"},
		{"a@b.com", "a***@b.com"},
		{"longname@domain.org", "l***@domain.org"},
		{"@invalid.com", "***"},
		{"noemail", "***"},
		{"", "***"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			assert.Equal(t, tt.expected, MaskEmail(tt.input))
		})
	}
}
