package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// DBConfig is how the server reaches MySQL. The database must already exist.
// The server creates its tables on startup.
type DBConfig struct {
	Host     string
	Port     string
	User     string
	Password string
	Database string
}

func (c DBConfig) normalized() (DBConfig, error) {
	if c.Host == "" {
		c.Host = "127.0.0.1"
	}
	if c.Port == "" {
		c.Port = "3306"
	}
	if c.User == "" {
		return DBConfig{}, errors.New("mysql user is required")
	}
	if c.Database == "" {
		return DBConfig{}, errors.New("mysql database is required")
	}
	return c, nil
}

func (c DBConfig) mysqlConfig() (*mysql.Config, error) {
	c, err := c.normalized()
	if err != nil {
		return nil, err
	}
	cfg := mysql.NewConfig()
	cfg.User = c.User
	cfg.Passwd = c.Password
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(c.Host, c.Port)
	cfg.DBName = c.Database
	cfg.Collation = "utf8mb4_bin"
	cfg.Params = map[string]string{"charset": "utf8mb4"}
	cfg.Timeout = 10 * time.Second
	cfg.ParseTime = false
	return cfg, nil
}

func (c DBConfig) dsn() (string, error) {
	cfg, err := c.mysqlConfig()
	if err != nil {
		return "", err
	}
	return cfg.FormatDSN(), nil
}

// ProvisionTestDB creates a throwaway database and returns a config that
// opens it. cleanup drops the database. The admin account is root unless
// DLOG_MYSQL_ROOT_USER or DLOG_MYSQL_ROOT_PASSWORD is set. The password
// defaults to dlog-root, the same value the lab compose file uses.
func ProvisionTestDB() (DBConfig, func(), error) {
	admin := DBConfig{
		Host:     envDefault("DLOG_MYSQL_HOST", "127.0.0.1"),
		Port:     envDefault("DLOG_MYSQL_PORT", "3306"),
		User:     envDefault("DLOG_MYSQL_ROOT_USER", "root"),
		Password: envDefault("DLOG_MYSQL_ROOT_PASSWORD", "dlog-root"),
		Database: "mysql",
	}
	dsn, err := admin.dsn()
	if err != nil {
		return DBConfig{}, nil, err
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return DBConfig{}, nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return DBConfig{}, nil, fmt.Errorf("mysql test database: %w", err)
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		db.Close()
		return DBConfig{}, nil, err
	}
	name := "dlog_test_" + hex.EncodeToString(buf[:])
	if _, err := db.Exec("CREATE DATABASE " + quoteIdent(name) + " CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"); err != nil {
		db.Close()
		return DBConfig{}, nil, err
	}
	cfg := admin
	cfg.Database = name
	cleanup := func() {
		_, _ = db.Exec("DROP DATABASE IF EXISTS " + quoteIdent(name))
		_ = db.Close()
	}
	return cfg, cleanup, nil
}

func envDefault(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func quoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}
