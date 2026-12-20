//go:build !((darwin && (amd64 || arm64)) || (freebsd && (amd64 || arm64)) || (linux && (386 || amd64 || arm || arm64 || loong64 || ppc64le || riscv64 || s390x)) || (windows && (386 || amd64 || arm64)))

package sqlitedriver

import (
	"database/sql"
	"fmt"
	"net/url"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// Open opens a SQLite database using the WASM-backed ncruces/go-sqlite3 driver.
func Open(path string, opts Options) (*sql.DB, error) {
	params := url.Values{}
	if opts.ReadOnly {
		params.Set("mode", "ro")
	} else if opts.CreateIfMissing {
		params.Set("mode", "rwc")
	}
	if opts.TxLockImmediate {
		params.Set("_txlock", "immediate")
	}
	dsn := fileURI(path)
	if encoded := params.Encode(); encoded != "" {
		dsn += "?" + encoded
	}
	var initConn func(*sqlite3.Conn) error
	if len(opts.Pragmas) > 0 {
		pragmas := append([]Pragma(nil), opts.Pragmas...)
		initConn = func(c *sqlite3.Conn) error {
			for _, pragma := range pragmas {
				if err := c.Exec(fmt.Sprintf("PRAGMA %s = %s;", pragma.Name, pragma.Value)); err != nil {
					return fmt.Errorf("failed to set pragma %q: %w", pragma.Name, err)
				}
			}
			return nil
		}
	}
	db, err := driver.Open(dsn, initConn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	return db, nil
}
