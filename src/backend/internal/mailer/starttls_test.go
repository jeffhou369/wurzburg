package mailer

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"net"
	"net/http/httptest"
	"net/smtp"
	"strings"
	"testing"
	"time"
)

func TestRequiredSTARTTLS(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	cert := fixture.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	fixture.Close()
	for _, mode := range []string{"unavailable", "rejected", "accepted"} {
		t.Run(mode, func(t *testing.T) {
			local, peer := net.Pipe()
			defer func() { _ = local.Close() }()
			_ = local.SetDeadline(time.Now().Add(4 * time.Second))
			_ = peer.SetDeadline(time.Now().Add(4 * time.Second))
			delivered := make(chan bool, 1)
			go func() {
				defer func() { _ = peer.Close() }()
				conn := peer
				reader := bufio.NewReader(conn)
				secure := false
				accepted := false
				defer func() { delivered <- accepted }()
				_, _ = fmt.Fprint(conn, "220 test ESMTP\r\n")
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						if mode != "unavailable" && !secure {
							_, _ = fmt.Fprint(conn, "250-test\r\n250 STARTTLS\r\n")
						} else {
							_, _ = fmt.Fprint(conn, "250 test\r\n")
						}
					case strings.HasPrefix(line, "STARTTLS"):
						if mode == "rejected" {
							_, _ = fmt.Fprint(conn, "454 TLS unavailable\r\n")
							return
						}
						_, _ = fmt.Fprint(conn, "220 Ready\r\n")
						secured := tls.Server(peer, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
						if secured.Handshake() != nil {
							return
						}
						conn = secured
						reader = bufio.NewReader(conn)
						secure = true
					case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						if !secure {
							return
						}
						_, _ = fmt.Fprint(conn, "250 OK\r\n")
					case strings.HasPrefix(line, "DATA"):
						_, _ = fmt.Fprint(conn, "354 continue\r\n")
						for {
							line, err = reader.ReadString('\n')
							if err != nil {
								return
							}
							if line == ".\r\n" {
								break
							}
						}
						accepted = secure
						_, _ = fmt.Fprint(conn, "250 accepted\r\n")
					case strings.HasPrefix(line, "QUIT"):
						_, _ = fmt.Fprint(conn, "221 bye\r\n")
						return
					default:
						return
					}
				}
			}()
			client, err := smtp.NewClient(local, "example.com")
			if err != nil {
				t.Fatal(err)
			}
			err = submitMessage(client, SMTPConfig{TLSMode: "starttls", Sender: "sender@example.test"}, interfaces.MailMessage{To: []string{"reader@example.test"}}, []byte("test\r\n"), &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12})
			_ = client.Close()
			if ok := <-delivered; ok != (mode == "accepted") || (err == nil) != ok {
				t.Fatalf("投遞 %v，錯誤 %v", ok, err)
			}
		})
	}
}
