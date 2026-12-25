package engine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
)

type Transaction struct {
	tx      *sql.Tx
	conn    *sql.Conn
	manager *Manager
	config  Connection
	cancel  context.CancelFunc
	finish  sync.Once
	started time.Time
}

// Session pins one physical database connection for a native wire-protocol
// client. Unlike an HTTP request, database clients expect SET state, temporary
// objects, prepared/session state, and transactions to survive across commands.
type Session struct {
	conn     *sql.Conn
	manager  *Manager
	config   Connection
	tx       *sql.Tx
	lifetime context.Context
	cancel   context.CancelFunc
	closed   bool
}

func (m *Manager) OpenSession(ctx context.Context, connection Connection) (*Session, error) {
	db, err := m.database(connection)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	return &Session{conn: conn, manager: m, config: connection, lifetime: lifetime, cancel: cancel}, nil
}

func (s *Session) Begin(options TransactionOptions) error {
	if s.config.Engine == "clickhouse" || s.config.Engine == "mongodb" {
		return errors.New("interactive transactions are not supported for this engine")
	}
	if s.closed {
		return errors.New("database session is closed")
	}
	if s.tx != nil {
		return errors.New("transaction is already active")
	}
	txOptions, err := sqlTransactionOptions(options)
	if err != nil {
		return err
	}
	s.tx, err = s.conn.BeginTx(s.lifetime, txOptions)
	return err
}

func (s *Session) InTransaction() bool { return s != nil && s.tx != nil }

func (s *Session) Execute(ctx context.Context, query string, maxRows int) (Result, error) {
	if s == nil || s.closed {
		return Result{}, errors.New("database session is closed")
	}
	started := time.Now()
	if returnsRows(query) {
		var rows *sql.Rows
		var err error
		if s.tx != nil {
			rows, err = s.tx.QueryContext(ctx, query)
		} else {
			rows, err = s.conn.QueryContext(ctx, query)
		}
		if err != nil {
			return Result{}, err
		}
		defer rows.Close()
		result, err := readRows(rows, maxRows)
		result.DurationMS = time.Since(started).Milliseconds()
		return result, err
	}
	var execution sql.Result
	var err error
	if s.tx != nil {
		execution, err = s.tx.ExecContext(ctx, query)
	} else {
		execution, err = s.conn.ExecContext(ctx, query)
	}
	if err != nil {
		return Result{}, err
	}
	affected, _ := execution.RowsAffected()
	return Result{RowsAffected: affected, DurationMS: time.Since(started).Milliseconds()}, nil
}

func (s *Session) Query(ctx context.Context, query string) (*RowStream, error) {
	if s == nil || s.closed {
		return nil, errors.New("database session is closed")
	}
	started := time.Now()
	var rows *sql.Rows
	var err error
	var origins []domain.ColumnOrigin
	if s.tx != nil {
		rows, err = s.tx.QueryContext(ctx, query)
	} else {
		origins = s.manager.columnOrigins(ctx, s.config, s.conn, query)
		rows, err = s.conn.QueryContext(ctx, query)
	}
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return nil, err
	}
	return newRowStream(rows, columns, origins, started, nil), nil
}

func (s *Session) Commit() error {
	if s == nil || s.tx == nil {
		return nil
	}
	err := s.tx.Commit()
	s.tx = nil
	return err
}

func (s *Session) Rollback() error {
	if s == nil || s.tx == nil {
		return nil
	}
	err := s.tx.Rollback()
	s.tx = nil
	return err
}

// discardConn gives a pinned connection back without returning it to the
// pool. A session or a manual transaction can leave settings, variables,
// temporary objects or a cursor behind, and whoever got that connection next
// would inherit them, so it is reported bad and the pool closes it. Raw closes
// the Conn itself once it reports that, which is why the error it hands back
// is the signal rather than a failure.
func discardConn(conn *sql.Conn) error {
	if conn == nil {
		return nil
	}
	if err := conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		return errors.Join(err, conn.Close())
	}
	return nil
}

func (s *Session) Close() error {
	if s == nil || s.closed {
		return nil
	}
	s.closed = true
	var result error
	if s.tx != nil {
		result = s.tx.Rollback()
		s.tx = nil
	}
	s.cancel()
	return errors.Join(result, discardConn(s.conn))
}

func (m *Manager) Begin(ctx context.Context, connection Connection) (*Transaction, error) {
	return m.BeginWithOptions(ctx, connection, TransactionOptions{})
}

type TransactionOptions struct {
	Isolation string
	ReadOnly  bool
}

func (m *Manager) BeginWithOptions(ctx context.Context, connection Connection, options TransactionOptions) (*Transaction, error) {
	if connection.Engine == "clickhouse" || connection.Engine == "mongodb" {
		return nil, errors.New("interactive transactions are not supported for this engine")
	}
	db, err := m.database(connection)
	if err != nil {
		return nil, err
	}
	// Acquire the dedicated connection with the caller's deadline, then give
	// the transaction its own lifetime. Passing the HTTP request context to
	// BeginTx would make database/sql roll the transaction back as soon as the
	// begin handler returns and cancels that request context.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	txOptions, err := sqlTransactionOptions(options)
	if err != nil {
		cancel()
		_ = conn.Close()
		return nil, err
	}
	tx, err := conn.BeginTx(lifetime, txOptions)
	if err != nil {
		cancel()
		_ = conn.Close()
		return nil, err
	}
	return &Transaction{tx: tx, conn: conn, manager: m, config: connection, cancel: cancel, started: time.Now()}, nil
}

func sqlTransactionOptions(options TransactionOptions) (*sql.TxOptions, error) {
	isolation := strings.ToLower(strings.Join(strings.Fields(options.Isolation), " "))
	level := sql.LevelDefault
	switch isolation {
	case "", "default":
	case "read uncommitted":
		level = sql.LevelReadUncommitted
	case "read committed":
		level = sql.LevelReadCommitted
	case "repeatable read":
		level = sql.LevelRepeatableRead
	case "snapshot":
		level = sql.LevelSnapshot
	case "serializable":
		level = sql.LevelSerializable
	default:
		return nil, fmt.Errorf("unsupported transaction isolation level %q", options.Isolation)
	}
	return &sql.TxOptions{Isolation: level, ReadOnly: options.ReadOnly}, nil
}

func (t *Transaction) Execute(ctx context.Context, query string, maxRows int) (Result, error) {
	started := time.Now()
	if returnsRows(query) {
		rows, err := t.tx.QueryContext(ctx, query)
		if err != nil {
			return Result{}, err
		}
		defer rows.Close()
		result, err := readRows(rows, maxRows)
		result.DurationMS = time.Since(started).Milliseconds()
		return result, err
	}
	execution, err := t.tx.ExecContext(ctx, query)
	if err != nil {
		return Result{}, err
	}
	affected, _ := execution.RowsAffected()
	return Result{RowsAffected: affected, DurationMS: time.Since(started).Milliseconds()}, nil
}

func (t *Transaction) Query(ctx context.Context, query string) (*RowStream, error) {
	started := time.Now()
	// Origins let Studio edit rows of the result inside the transaction too.
	origins := t.manager.columnOrigins(ctx, t.config, t.conn, query)
	rows, err := t.tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return nil, err
	}
	return newRowStream(rows, columns, origins, started, nil), nil
}

func (t *Transaction) close(commit bool) error {
	var result error
	t.finish.Do(func() {
		if commit {
			result = t.tx.Commit()
		} else {
			result = t.tx.Rollback()
		}
		t.cancel()
		result = errors.Join(result, discardConn(t.conn))
	})
	return result
}

func (t *Transaction) Commit() error { return t.close(true) }

func (t *Transaction) Rollback() error { return t.close(false) }

// TransactionState describes whether a manual transaction can continue.
type TransactionState string

const (
	TransactionActive TransactionState = "active"
	// TransactionAborted: PostgreSQL rejects further statements after an
	// error; only rollback is possible and commit applies nothing.
	TransactionAborted TransactionState = "aborted"
	// TransactionLost: the pinned connection is gone (statement cancel,
	// server kill, network failure). The database discards uncommitted work
	// when the session ends, so the transaction cannot be resumed.
	TransactionLost TransactionState = "lost"
)

// State inspects the pinned connection after an error. All three bundled
// drivers close the connection when a statement context is cancelled, so a
// stopped statement inside a transaction also reports TransactionLost.
func (t *Transaction) State() TransactionState {
	state := TransactionActive
	err := t.conn.Raw(func(driverConn any) error {
		if pg, ok := driverConn.(*stdlib.Conn); ok {
			if pg.Conn().IsClosed() {
				state = TransactionLost
			} else if pg.Conn().PgConn().TxStatus() == 'E' {
				state = TransactionAborted
			}
			return nil
		}
		if validator, ok := driverConn.(driver.Validator); ok && !validator.IsValid() {
			state = TransactionLost
		}
		return nil
	})
	if err != nil {
		return TransactionLost
	}
	return state
}
