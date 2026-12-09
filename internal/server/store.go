package server

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"dlog/internal/protocol"

	"github.com/go-sql-driver/mysql"
)

const (
	HostEnabled  = "enabled"
	HostDisabled = "disabled"
	OnlineWindow = 45 * time.Second
)

var (
	ErrNotFound           = errors.New("not found")
	ErrConflict           = errors.New("already exists")
	ErrUnauthorized       = errors.New("unauthorized")
	ErrDisabled           = errors.New("disabled")
	ErrLastAdmin          = errors.New("last admin")
	ErrInvalid            = errors.New("invalid")
	ErrRegistrationClosed = errors.New("registration closed")
	ErrDirectory          = errors.New("directory unavailable")
	ErrDirectoryAccount   = errors.New("directory account")
	ErrContainerRunning   = errors.New("container is running")
)

type Store struct {
	db             *sql.DB
	mu             sync.RWMutex
	compactMu      sync.Mutex
	settings       Settings
	settingsLoaded bool
}

func Open(cfg DBConfig) (*Store, error) {
	dsn, err := cfg.dsn()
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if err := execScript(db, schema); err != nil {
		db.Close()
		return nil, err
	}
	st := &Store{db: db}
	if err := st.loadSettings(); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

func execScript(db *sql.DB, script string) error {
	for _, stmt := range strings.Split(script, ";") {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("schema: %w", err)
		}
	}
	return nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

const schema = `
CREATE TABLE IF NOT EXISTS host_groups (
  id VARCHAR(64) NOT NULL,
  name VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
  created_at BIGINT NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_host_groups_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS hosts (
  id VARCHAR(64) NOT NULL,
  hostname VARCHAR(128) NOT NULL,
  display_name VARCHAR(128) NOT NULL DEFAULT '',
  token_hash VARCHAR(64) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'enabled',
  agent_version VARCHAR(64) NOT NULL DEFAULT '',
  docker_version VARCHAR(64) NOT NULL DEFAULT '',
  metadata TEXT NOT NULL,
  dropped BIGINT NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL,
  last_seen_at BIGINT NULL,
  group_id VARCHAR(64) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_hosts_hostname (hostname),
  UNIQUE KEY idx_hosts_token (token_hash),
  KEY idx_hosts_group (group_id),
  CONSTRAINT fk_hosts_group FOREIGN KEY (group_id) REFERENCES host_groups (id) ON DELETE SET NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS containers (
  host_id VARCHAR(64) NOT NULL,
  container_id VARCHAR(128) NOT NULL,
  name VARCHAR(128) NOT NULL,
  image VARCHAR(256) NOT NULL DEFAULT '',
  labels MEDIUMTEXT NOT NULL,
  state VARCHAR(16) NOT NULL DEFAULT 'running',
  last_seen_at BIGINT NOT NULL,
  PRIMARY KEY (host_id, container_id),
  CONSTRAINT fk_containers_host FOREIGN KEY (host_id) REFERENCES hosts (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS logs (
  id BIGINT NOT NULL AUTO_INCREMENT,
  host_id VARCHAR(64) NOT NULL,
  container_id VARCHAR(128) NOT NULL,
  container_name VARCHAR(128) NOT NULL,
  image VARCHAR(256) NOT NULL DEFAULT '',
  stream VARCHAR(16) NOT NULL,
  ts BIGINT NOT NULL,
  message TEXT NOT NULL,
  line_key VARCHAR(64) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_logs_line (host_id, line_key),
  KEY idx_logs_host_id (host_id, id),
  KEY idx_logs_host_ctr_id (host_id, container_id, id),
  KEY idx_logs_ts (ts),
  CONSTRAINT fk_logs_host FOREIGN KEY (host_id) REFERENCES hosts (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS users (
  id VARCHAR(64) NOT NULL,
  username VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
  password_hash VARCHAR(128) NOT NULL,
  role VARCHAR(16) NOT NULL,
  all_hosts TINYINT NOT NULL DEFAULT 1,
  source VARCHAR(16) NOT NULL DEFAULT 'local',
  created_at BIGINT NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY idx_users_username (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS user_groups (
  user_id VARCHAR(64) NOT NULL,
  group_id VARCHAR(64) NOT NULL,
  PRIMARY KEY (user_id, group_id),
  KEY idx_user_groups_group (group_id),
  CONSTRAINT fk_user_groups_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE,
  CONSTRAINT fk_user_groups_group FOREIGN KEY (group_id) REFERENCES host_groups (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS sessions (
  id_hash VARCHAR(64) NOT NULL,
  user_id VARCHAR(64) NOT NULL,
  expires_at BIGINT NOT NULL,
  PRIMARY KEY (id_hash),
  KEY idx_sessions_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS settings (
  skey VARCHAR(64) NOT NULL,
  value TEXT NOT NULL,
  PRIMARY KEY (skey)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pending_hosts (
  hostname VARCHAR(128) NOT NULL,
  agent_version VARCHAR(64) NOT NULL DEFAULT '',
  requested_at BIGINT NOT NULL,
  PRIMARY KEY (hostname)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
`

func isUnique(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

func clipVersion(s string) string {
	return protocol.Clip(strings.TrimSpace(s), protocol.MaxVersion)
}
