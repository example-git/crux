//go:build !((darwin && (amd64 || arm64)) || (freebsd && (amd64 || arm64)) || (linux && (386 || amd64 || arm || arm64 || loong64 || ppc64le || riscv64 || s390x)) || (windows && (386 || amd64 || arm64)))

package sqlitedriver

import (
	"database/sql"
	"fmt"
	"net/url"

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
	for _, pragma := range opts.Pragmas {
		params.Add("_pragma", fmt.Sprintf("%s(%s)", pragma.Name, pragma.Value))
	}
	dsn := fileURI(path)
	if encoded := params.Encode(); encoded != "" {
		dsn += "?" + encoded
	}
	connector, err := (&driver.SQLite{}).OpenConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	return sql.OpenDB(wrapConnector(connector, opts.OnClose)), nil
}
