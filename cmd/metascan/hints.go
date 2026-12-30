package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// hintError adds the next step to an error message.
type hintError struct {
	error
	hint string
}

func (e hintError) Unwrap() error { return e.error }

func withHint(err error, hint string) error { return hintError{err, hint} }

// hintFor returns what to do about err, or "" when the message says enough.
func hintFor(err error) string {
	var he hintError
	if errors.As(err, &he) {
		return he.hint
	}

	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "28P01":
			return "The user name or password is wrong. Check the connection string."
		case "28000":
			return "The server refuses this user, database or host, or wants TLS. Check pg_hba.conf and sslmode."
		case "3D000":
			return "That database does not exist on this server. Check the end of the connection string."
		case "53300":
			return "The server has no free connections. Try again later."
		}
		return ""
	}
	var my *mysql.MySQLError
	if errors.As(err, &my) {
		switch my.Number {
		case 1045:
			return "The user name or password is wrong, or this user may not connect from here."
		case 1044:
			return "This user has no access to that database."
		case 1049:
			return "That database does not exist on this server. Check the end of the connection string."
		}
		return ""
	}

	var dns *net.DNSError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var notTLS tls.RecordHeaderError
	msg := err.Error()
	switch {
	case strings.Contains(msg, "refused TLS connection"), strings.Contains(msg, "TLS requested but server does not support TLS"):
		return "The server does not use TLS. For a local test server, turn TLS off, for example with sslmode=disable."
	case errors.As(err, &notTLS):
		return "The server does not use TLS on this port. Check the port, or connect without TLS."
	case errors.As(err, &unknownCA):
		return "The server certificate is signed by an authority this computer does not trust."
	case errors.As(err, &hostname):
		return "The server certificate is for another host name. Connect with the name in the certificate."
	case errors.As(err, &dns):
		return "The host name cannot be found. Check its spelling, and that this computer is on the right network."
	case strings.Contains(msg, "refused"):
		return "Nothing accepts connections there. Check the host and port, and that the server has started."
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "i/o timeout"):
		return "The server did not answer in time. Check the host, port and firewall, or allow more time with --timeout."
	case strings.Contains(msg, "postgres: connect: cannot parse the connection string"):
		return "A PostgreSQL connection string looks like postgres://user:password@host:5432/database. Write special characters in the password as %40 for @, %2F for /, and so on."
	case strings.Contains(msg, "mysql: cannot parse the connection string"):
		return "A MySQL connection string looks like user:password@tcp(host:3306)/database."
	case strings.Contains(msg, "no such schema"), strings.Contains(msg, "no such database"):
		return "Check the spelling, and that the migrations have run."
	}
	return ""
}
