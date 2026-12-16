package wallet_test

import (
	"errors"
	"github/arifidris/payments/internal/platform/postgres"
	"github/arifidris/payments/internal/wallet"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newPool connects to the database in WALLET_TEST_DATABASE_URL. Without it the
// test is skipped, so go test ./... still passes on a machine without Docker.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("WALLET_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("WALLET_TEST_DATABASE_URL not set, skipping integration test")
	}
	pool, err := postgres.NewPool(t.Context(), dsn, 4)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// newStore returns a Store on the test database.
func newStore(t *testing.T) *wallet.Store {
	t.Helper()
	return wallet.NewStore(newPool(t))
}

// newAccount opens a fresh JPY account, so every test works on its own data.
func newAccount(t *testing.T, s *wallet.Store, name string, side wallet.Direction) uuid.UUID {
	t.Helper()
	owner := uuid.New()
	acc, err := s.CreateAccount(t.Context(), wallet.NewAccount{
		Kind:          wallet.KindWallet,
		OwnerID:       &owner,
		Name:          name,
		Currency:      "JPY",
		NormalBalance: side,
	})
	if err != nil {
		t.Fatalf("create account %s: %v", name, err)
	}
	return acc.ID
}

// balance returns an account's current balance
func balance(t *testing.T, s *wallet.Store, id uuid.UUID) int64 {
	t.Helper()
	b, err := s.Balance(t.Context(), id)
	if err != nil {
		t.Fatalf("balance: %v", err)
	}
	return b.Balance
}

func TestPostTransaction(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	bank := newAccount(t, s, "bank", wallet.Debit)
	makoto := newAccount(t, s, "Makoto", wallet.Credit)

	tx, err := s.PostTransaction(t.Context(), wallet.NewTransaction{
		Description: "Makoto deposits JPY1000",
		Postings: []wallet.Posting{
			{AccountID: bank, Direction: wallet.Debit, Amount: 1000, Currency: "JPY"},
			{AccountID: makoto, Direction: wallet.Credit, Amount: 1000, Currency: "JPY"},
		},
	})
	if err != nil {
		t.Fatalf("post transaction: %v", err)
	}

	if got := balance(t, s, bank); got != 1000 {
		t.Errorf("bank balance = %d, want 5000", got)
	}
	if got := balance(t, s, makoto); got != 1000 {
		t.Errorf("makoto balance = %d, want 1000", got)
	}

	entries, err := s.Entries(t.Context(), makoto, 0, 10)
	if err != nil {
		t.Fatalf("entries: %v", err)
	}
	if len(entries) != 1 || entries[0].TransactionID != tx.ID {
		t.Errorf("makoto has %d entries, want 1 in transaction %s", len(entries), tx.ID)
	}
}

func TestPostTransactionRejectsUnbalanced(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	makoto := newAccount(t, s, "makoto", wallet.Credit)
	kagawa := newAccount(t, s, "kagawa", wallet.Credit)

	// Makoto pays JPY1000, but Kagawa only receive JPY 950: 50 yen  would vanish.
	_, err := s.PostTransaction(t.Context(), wallet.NewTransaction{
		Description: "makoto pays kagawa JPY1000",
		Postings: []wallet.Posting{
			{AccountID: makoto, Direction: wallet.Debit, Amount: 1000, Currency: "JPY"},
			{AccountID: kagawa, Direction: wallet.Credit, Amount: 950, Currency: "JPY"},
		},
	})

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("got error %v, want a check_violation (23514) from Postgres", err)
	}
	t.Logf("rejected by Postgres: %s", pgErr.Message)

	// Atomic: the entries inserted before the failed commit were rolled back too.
	if got := balance(t, s, makoto); got != 0 {
		t.Errorf("makoto balance = %d, want 0", got)
	}
	if got := balance(t, s, kagawa); got != 0 {
		t.Errorf("kagawa balance = %d, want 0", got)
	}
}

func TestAccountNotFound(t *testing.T) {
	t.Parallel()
	s := newStore(t)

	_, err := s.Account(t.Context(), uuid.New())
	if !errors.Is(err, wallet.ErrAccountNotFound) {
		t.Fatalf("got error %v, want ErrAccountNotFound", err)
	}
}
