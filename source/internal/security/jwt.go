package security

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
)

type Claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}
type TokenValidator struct {
	Key              []byte
	Issuer, Audience string
	Now              func() time.Time
}

// Limits of the teaching contract.
const (
	MinKeyBytes   = 32
	MaxTokenBytes = 8 << 10
	MaxTokenTTL   = 15 * time.Minute
)

// Roles: a reader may read; a writer may read and write.
const (
	RoleReader = "reader"
	RoleWriter = "writer"
)

// Allowed reports whether role grants requiredRole.
func Allowed(role, requiredRole string) bool {
	switch requiredRole {
	case RoleReader:
		return role == RoleReader || role == RoleWriter
	case RoleWriter:
		return role == RoleWriter
	}
	return false
}

func (v TokenValidator) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

// Validate checks signature, algorithm, issuer, audience, exp, nbf, subject
// and role, in that order. A credential problem returns ErrUnauthenticated; a
// valid token whose role lacks requiredRole returns ErrForbidden.
func (v TokenValidator) Validate(raw, requiredRole string) (Claims, error) {
	if len(v.Key) < MinKeyBytes || v.Issuer == "" || v.Audience == "" {
		return Claims{}, fmt.Errorf("%w: validator misconfigured", ErrUnauthenticated)
	}
	if requiredRole != RoleReader && requiredRole != RoleWriter {
		return Claims{}, fmt.Errorf("%w: unknown required role", ErrForbidden)
	}
	if raw == "" || len(raw) > MaxTokenBytes {
		return Claims{}, fmt.Errorf("%w: token missing or too long", ErrUnauthenticated)
	}
	var c Claims
	tok, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return v.Key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(v.Issuer),
		jwt.WithAudience(v.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithNotBeforeRequired(),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil || !tok.Valid {
		return Claims{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	if c.Subject == "" {
		return Claims{}, fmt.Errorf("%w: subject required", ErrUnauthenticated)
	}
	if c.Role != RoleReader && c.Role != RoleWriter {
		return Claims{}, fmt.Errorf("%w: unsupported role", ErrUnauthenticated)
	}
	if !Allowed(c.Role, requiredRole) {
		return c, fmt.Errorf("%w: role %s lacks %s", ErrForbidden, c.Role, requiredRole)
	}
	return c, nil
}

// Issue signs a token for this node's own peer calls (role reader, subject
// the node ID). Holding the shared HS256 key allows this; see the threat
// model for why that is a limitation of the teaching design.
func (v TokenValidator) Issue(subject, role string, ttl time.Duration) (string, error) {
	if len(v.Key) < MinKeyBytes || subject == "" || ttl <= 0 || ttl > MaxTokenTTL || (role != RoleReader && role != RoleWriter) {
		return "", errors.New("invalid token request")
	}
	now := v.now()
	c := Claims{Role: role, RegisteredClaims: jwt.RegisteredClaims{Subject: subject, Issuer: v.Issuer, Audience: jwt.ClaimStrings{v.Audience},
		IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now.Add(-time.Second)), ExpiresAt: jwt.NewNumericDate(now.Add(ttl))}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(v.Key)
}

// BearerToken extracts the token from exactly one "Authorization: Bearer x"
// header value.
func BearerToken(values []string) (string, bool) {
	if len(values) != 1 {
		return "", false
	}
	scheme, tok, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" || strings.ContainsAny(tok, " \t") {
		return "", false
	}
	return tok, true
}

// Require passes the request to next only after a valid bearer token with
// requiredRole: 401 with WWW-Authenticate for missing or invalid credentials,
// 403 for a valid token without the role. The verified claims are attached to
// the request context. Bearer strings are never logged.
func Require(v TokenValidator, requiredRole string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := BearerToken(r.Header.Values("Authorization"))
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="cw2"`)
			writeError(w, http.StatusUnauthorized, "missing_or_malformed_token")
			return
		}
		c, err := v.Validate(tok, requiredRole)
		switch {
		case errors.Is(err, ErrForbidden):
			writeError(w, http.StatusForbidden, "insufficient_role")
			return
		case err != nil:
			w.Header().Set("WWW-Authenticate", `Bearer realm="cw2", error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, "invalid_token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), privateContextKey{}, c)))
	})
}

func writeError(w http.ResponseWriter, code int, label string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	fmt.Fprintf(w, "{\"error\":%q}\n", label)
}
