// Command adduser creates an employee account or resets an existing password.
//
// It is a small operator tool, not an HTTP endpoint: it reads DATABASE_URL the
// same way the server does, hashes the password with the same argon2id settings
// as login, and writes through the generated sqlc queries.
//
// Create:
//
//	go run ./cmd/adduser -username alice -display-name "Alice" -role admin
//
// Reset an existing password:
//
//	go run ./cmd/adduser -username alice -reset-password
//
// Check whether a password matches the stored hash (changes nothing):
//
//	go run ./cmd/adduser -username alice -verify-password
package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/config"
	"github.com/gaborgoczan/nacho/internal/database"
	"github.com/gaborgoczan/nacho/internal/db"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "adduser:", err)
		os.Exit(1)
	}
}

func run() error {
	username := flag.String("username", "", "login name (case-insensitive, required)")
	displayName := flag.String("display-name", "", "name shown in the UI (defaults to the username)")
	role := flag.String("role", "waiter", "role: admin, manager, or waiter")
	resetPassword := flag.Bool("reset-password", false, "reset the password of an existing user instead of creating one")
	verifyPassword := flag.Bool("verify-password", false, "check a password against the stored hash without changing anything")
	passwordStdin := flag.Bool("password-stdin", false, "read the password from stdin instead of prompting")
	flag.Parse()

	if *resetPassword && *verifyPassword {
		return errors.New("-reset-password and -verify-password cannot be combined")
	}

	switch *role {
	case "admin", "manager", "waiter":
	default:
		return fmt.Errorf("role must be admin, manager, or waiter, got %q", *role)
	}

	usernameValue := strings.ToLower(strings.TrimSpace(*username))
	if usernameValue == "" {
		return errors.New("username is required")
	}
	if strings.ContainsAny(usernameValue, " \t") {
		return errors.New("username must not contain spaces")
	}

	displayNameValue := strings.TrimSpace(*displayName)
	if displayNameValue == "" {
		displayNameValue = usernameValue
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	existing, lookupErr := lookupUser(ctx, cfg.DatabaseURL, usernameValue)
	if lookupErr != nil {
		return lookupErr
	}
	if *verifyPassword {
		if !existing.found {
			return fmt.Errorf("user %q does not exist", usernameValue)
		}
		return verifyUserPassword(existing.passwordHash, usernameValue, *passwordStdin)
	}
	switch {
	case existing.found && *resetPassword:
		return resetUserPassword(ctx, cfg.DatabaseURL, existing.id, usernameValue, *passwordStdin)
	case existing.found:
		return fmt.Errorf("user %q already exists (use -reset-password to change its password)", usernameValue)
	}

	if *resetPassword {
		return fmt.Errorf("user %q does not exist", usernameValue)
	}

	password, err := readPassword(*passwordStdin)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}

	sqlDB, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	id, err := db.New(sqlDB).CreateUser(ctx, db.CreateUserParams{
		Username:     usernameValue,
		DisplayName:  displayNameValue,
		Role:         *role,
		PasswordHash: hash,
	})
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}

	fmt.Printf("created user %q (id %d, role %s)\n", usernameValue, id, *role)
	return nil
}

type foundUser struct {
	id           int64
	passwordHash string
	found        bool
}

func lookupUser(ctx context.Context, databaseURL, username string) (foundUser, error) {
	sqlDB, err := database.Open(ctx, databaseURL)
	if err != nil {
		return foundUser{}, err
	}
	defer sqlDB.Close()

	user, err := db.New(sqlDB).GetUserByUsername(ctx, username)
	switch {
	case err == nil:
		return foundUser{id: user.ID, passwordHash: user.PasswordHash, found: true}, nil
	case errors.Is(err, sql.ErrNoRows):
		return foundUser{}, nil
	default:
		return foundUser{}, fmt.Errorf("look up user: %w", err)
	}
}

func verifyUserPassword(hash, username string, passwordStdin bool) error {
	password, err := readPassword(passwordStdin)
	if err != nil {
		return err
	}

	err = auth.ComparePassword(hash, password)
	switch {
	case err == nil:
		fmt.Printf("password matches for user %q\n", username)
		return nil
	case errors.Is(err, auth.ErrInvalidCredentials):
		return fmt.Errorf("password does NOT match for user %q", username)
	default:
		return err
	}
}

func resetUserPassword(ctx context.Context, databaseURL string, userID int64, username string, passwordStdin bool) error {
	password, err := readPassword(passwordStdin)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}

	sqlDB, err := database.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	err = db.New(sqlDB).SetUserPassword(ctx, db.SetUserPasswordParams{
		PasswordHash: hash,
		ID:           userID,
	})
	if err != nil {
		return fmt.Errorf("reset password: %w", err)
	}

	fmt.Printf("reset password for user %q (id %d)\n", username, userID)
	return nil
}

func readPassword(fromStdin bool) (string, error) {
	if fromStdin {
		return readLine(os.Stdin)
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return readLine(os.Stdin)
	}

	fmt.Fprint(os.Stderr, "Password: ")
	first, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}

	fmt.Fprint(os.Stderr, "Confirm password: ")
	second, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read password confirmation: %w", err)
	}

	if string(first) != string(second) {
		return "", errors.New("passwords do not match")
	}

	return string(first), nil
}

func readLine(f *os.File) (string, error) {
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}
