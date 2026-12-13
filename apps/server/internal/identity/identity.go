// Package identity owns credentials and server-side sessions.
package identity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
	"example.com/cloud-code-sandbox/server/internal/platform/db"
	"github.com/alexedwards/scs/pgxstore"
	"github.com/alexedwards/scs/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrCredentials = errors.New("invalid credentials")
	ErrRate        = errors.New("login rate")
	username       = regexp.MustCompile("^[a-zA-Z0-9_-]{3,48}$")
)

type Service struct {
	*scs.SessionManager
	queries *db.Queries
	dummy   []byte
}

func New(pool *pgxpool.Pool, secure bool) *Service {
	sm := scs.New()
	sm.Store = pgxstore.NewWithCleanupInterval(pool, 0)
	sm.HashTokenInStore = true
	sm.Cookie.Name = "sandbox_session"
	sm.Cookie.SameSite = http.SameSiteStrictMode
	sm.Cookie.Secure = secure
	sm.Cookie.HttpOnly = true
	sm.Lifetime = 12 * time.Hour
	sm.ErrorFunc = func(w http.ResponseWriter, _ *http.Request, _ error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"session_error","message":"会话服务暂时不可用"}`))
	}
	dummy, _ := bcrypt.GenerateFromPassword([]byte(random()), bcrypt.DefaultCost)
	return &Service{sm, db.New(pool), dummy}
}

func random() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Create is only exposed through the administrative CLI. Never reset an existing account.
func Create(ctx context.Context, q *db.Queries, name, password string) (string, error) {
	if password == "" {
		password = random()
	}
	if !username.MatchString(name) || len(password) < 12 || len(password) > 72 {
		return "", model.ErrInvalid
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return password, q.AddUser(ctx, db.AddUserParams{Username: name, PasswordHash: string(hash)})
}

func (s *Service) Login(ctx context.Context, source string, in model.Login) (model.User, error) {
	var zero model.User
	if !username.MatchString(in.Username) || len(in.Password) > 72 {
		return zero, ErrCredentials
	}
	for _, key := range []string{"ip/" + source, "user/" + in.Username} {
		n, err := s.queries.Attempt(ctx, key)
		if err != nil {
			return zero, err
		}
		if n > 12 {
			return zero, ErrRate
		}
	}
	row, err := s.queries.FindUser(ctx, in.Username)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(in.Password))
		return zero, ErrCredentials
	}
	if err != nil {
		return zero, err
	}
	if bcrypt.CompareHashAndPassword([]byte(row.PasswordHash), []byte(in.Password)) != nil {
		return zero, ErrCredentials
	}
	if err = s.RenewToken(ctx); err != nil {
		return zero, err
	}
	s.Put(ctx, "id", row.UserID)
	s.Put(ctx, "username", row.Username)
	return model.User{ID: row.UserID, Username: row.Username}, nil
}
