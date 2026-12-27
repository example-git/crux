package sqlitedriver

import (
	"database/sql/driver"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"strings"
)

// Pragma configures a single SQLite PRAGMA on opened connections.
type Pragma struct {
	Name  string
	Value string
}

// Options configures a SQLite database connection across supported drivers.
type Options struct {
	ReadOnly        bool
	CreateIfMissing bool
	TxLockImmediate bool
	Pragmas         []Pragma
	OnClose         func() error
	WrapConnector   func(driver.Connector) driver.Connector
}

type closingConnector struct {
	driver.Connector
	onClose func() error
}

func (c *closingConnector) Close() error {
	var err error
	if closer, ok := c.Connector.(io.Closer); ok {
		err = closer.Close()
	}
	if c.onClose != nil {
		err = errors.Join(err, c.onClose())
	}
	return err
}

func wrapConnector(connector driver.Connector, opts Options) driver.Connector {
	if opts.WrapConnector != nil {
		connector = opts.WrapConnector(connector)
	}
	if opts.OnClose == nil {
		return connector
	}
	return &closingConnector{Connector: connector, onClose: opts.OnClose}
}

func fileURI(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path
	}
	normalized := filepath.ToSlash(path)
	if len(normalized) >= 3 && normalized[1] == ':' && (normalized[2] == '/' || normalized[2] == '\\') {
		normalized = "/" + strings.ReplaceAll(normalized, "\\", "/")
	} else if strings.HasPrefix(normalized, `\\`) {
		normalized = strings.ReplaceAll(normalized, "\\", "/")
	} else if !strings.HasPrefix(normalized, "/") {
		if abs, err := filepath.Abs(path); err == nil {
			normalized = filepath.ToSlash(abs)
			if !strings.HasPrefix(normalized, "/") {
				normalized = "/" + normalized
			}
		}
	}
	return (&url.URL{Scheme: "file", Path: normalized}).String()
}
