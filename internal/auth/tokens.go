package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Scope decides what an API token may do.
type Scope string

// Scopes of API tokens.
const (
	// ScopeRead shows devices, leases and the state of the servers.
	ScopeRead Scope = "read"
	// ScopeDisconnect may disconnect WiFi clients as well.
	ScopeDisconnect Scope = "disconnect"
)

const (
	tokensFile = "tokens.json"
	// TokenPrefix makes a token recognizable: next to other kinds of Bearer tokens, and
	// for people and secret scanners once it leaked.
	TokenPrefix = "kr_"
)

// Errors a caller can tell apart.
var (
	ErrUnknownToken = errors.New("unknown API token")
	ErrTokenExists  = errors.New("an API token of this name already exists")
	ErrInvalidToken = errors.New("invalid API token")
)

// Token is a login for a program, such as Home Assistant.
type Token struct {
	Name  string `json:"name"`
	Scope Scope  `json:"scope"`
	// Hash is empty in lists.
	Hash      string    `json:"hash,omitempty"`
	Created   time.Time `json:"created"`
	CreatedBy string    `json:"createdBy"`
}

// Tokens keeps the API tokens in a file in the data directory. It holds only their
// hashes; a plain hash is enough, as the tokens are random and not chosen by people.
type Tokens struct {
	path   string
	mu     sync.Mutex
	tokens map[string]Token
}

// LoadTokens reads the tokens of a data directory. A missing file means no tokens yet.
func LoadTokens(dir string) (*Tokens, error) {
	t := &Tokens{path: filepath.Join(dir, tokensFile), tokens: map[string]Token{}}
	data, err := os.ReadFile(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Token
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", tokensFile, err)
	}
	for _, token := range list {
		key := strings.ToLower(token.Name)
		_, twice := t.tokens[key]
		if twice || !userName.MatchString(token.Name) || !validScope(token.Scope) || token.Hash == "" {
			return nil, fmt.Errorf("%s: invalid token %q", tokensFile, token.Name)
		}
		t.tokens[key] = token
	}
	return t, nil
}

func validScope(s Scope) bool { return s == ScopeRead || s == ScopeDisconnect }

func sortedTokens(tokens map[string]Token) []Token {
	return slices.SortedFunc(maps.Values(tokens), func(a, b Token) int { return strings.Compare(a.Name, b.Name) })
}

func (t *Tokens) save(next map[string]Token) error {
	data, err := json.MarshalIndent(sortedTokens(next), "", "  ")
	if err != nil {
		return err
	}
	if err := writeDurably(t.path, append(data, '\n')); err != nil {
		return err
	}
	t.tokens = next
	return nil
}

// List returns the tokens without their hashes.
func (t *Tokens) List() []Token {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Token, 0, len(t.tokens))
	for _, token := range sortedTokens(t.tokens) {
		token.Hash = ""
		out = append(out, token)
	}
	return out
}

// Add creates a token and returns its secret, which cannot be read again later.
func (t *Tokens) Add(name string, scope Scope, createdBy string, now time.Time) (string, error) {
	if !userName.MatchString(name) {
		return "", fmt.Errorf("%w: the name %q may only have letters, digits and . _ @ -", ErrInvalidToken, name)
	}
	if !validScope(scope) {
		return "", fmt.Errorf("%w: unknown scope %q", ErrInvalidToken, scope)
	}
	random, err := RandomToken()
	if err != nil {
		return "", err
	}
	secret := TokenPrefix + random
	t.mu.Lock()
	defer t.mu.Unlock()
	key := strings.ToLower(name)
	if _, ok := t.tokens[key]; ok {
		return "", ErrTokenExists
	}
	next := maps.Clone(t.tokens)
	next[key] = Token{Name: name, Scope: scope, Hash: tokenHash(secret), Created: now.UTC(), CreatedBy: createdBy}
	if err := t.save(next); err != nil {
		return "", err
	}
	return secret, nil
}

// Delete revokes a token at once.
func (t *Tokens) Delete(name string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := strings.ToLower(name)
	if _, ok := t.tokens[key]; !ok {
		return ErrUnknownToken
	}
	next := maps.Clone(t.tokens)
	delete(next, key)
	return t.save(next)
}

// Verify returns the token a secret belongs to.
func (t *Tokens) Verify(secret string) (Token, bool) {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return Token{}, false
	}
	// comparing hashes tells an attacker nothing about the secret
	hash := tokenHash(secret)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, token := range t.tokens {
		if token.Hash == hash {
			return token, true
		}
	}
	return Token{}, false
}
