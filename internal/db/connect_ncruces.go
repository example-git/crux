//go:build !((darwin && (amd64 || arm64)) || (freebsd && (amd64 || arm64)) || (linux && (386 || amd64 || arm || arm64 || loong64 || ppc64le || riscv64 || s390x)) || (windows && (386 || amd64 || arm64)))

package db

import (
	"database/sql"
	"database/sql/driver"
	"path/filepath"

	"github.com/example-git/crux/internal/sqlitedriver"
)

func openDBReadOnly(dbPath string) (*sql.DB, error) {
	pragmaList := make([]sqlitedriver.Pragma, 0, len(readPragmas))
	for name, value := range readPragmas {
		pragmaList = append(pragmaList, sqlitedriver.Pragma{Name: name, Value: value})
	}
	return sqlitedriver.Open(dbPath, sqlitedriver.Options{
		ReadOnly:        true,
		TxLockImmediate: false,
		Pragmas:         pragmaList,
	})
}

func openDB(dbPath string, onClose func() error) (*sql.DB, error) {
	pragmaList := make([]sqlitedriver.Pragma, 0, len(pragmas))
	for name, value := range pragmas {
		pragmaList = append(pragmaList, sqlitedriver.Pragma{Name: name, Value: value})
	}
	dir := filepath.Dir(dbPath)
	return sqlitedriver.Open(dbPath, sqlitedriver.Options{
		TxLockImmediate: true,
		Pragmas:         pragmaList,
		OnClose:         onClose,
		WrapConnector: func(c driver.Connector) driver.Connector {
			return spaceGuardConnector{Connector: c, dir: dir}
		},
	})
}
