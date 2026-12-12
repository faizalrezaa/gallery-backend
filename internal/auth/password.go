package auth

import (
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

func ValidatePassword(password string) error {
	if !utf8.ValidString(password) || utf8.RuneCountInString(password) < 15 || strings.TrimSpace(password) == "" {
		return errors.New("password must contain at least 15 characters and cannot be blank")
	}
	if len(password) > 72 {
		return errors.New("password must be at most 72 bytes")
	}
	return nil
}

// BootstrapAdmin serializes the first-user check with other inserts, even on
// different hosts. Password hashing happens before acquiring the table lock.
func BootstrapAdmin(db *sql.DB, email, hash string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO users (email, password_hash)
		SELECT $1, $2 WHERE NOT EXISTS (SELECT 1 FROM users)`, email, hash)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("administrator already exists")
	}
	return tx.Commit()
}

func ResetPassword(db *sql.DB, email, hash string) error {
	result, err := db.Exec(
		"UPDATE users SET password_hash = $1, token_version = token_version + 1 WHERE email = $2",
		hash, email,
	)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("no user found with that email")
	}
	return nil
}
