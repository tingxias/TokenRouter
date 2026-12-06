package postgres

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// provider_supplier_presets_test.go verifies transactional supplier endpoint
// propagation through the PostgreSQL adapter. Its SQL expectations cover
// provider matching, endpoint-slot preservation, transaction events, and cache
// refresh after commit. A second case proves stale snapshots roll back before
// provider updates.

// supplierEndpointEventsFixture captures scheduler events and snapshot callbacks for transaction tests.
type supplierEndpointEventsFixture struct {
	event      ProviderEvent // Provider event emitted for matched provider records.
	payload    any           // Event payload containing provider identifiers.
	syncedIDs  []int64       // Provider IDs refreshed after transaction commit.
	writeCount int           // Scheduler event count captured by this fixture.
}

// Name returns the provider event label used by the fixture.
func (e *supplierEndpointEventsFixture) Name(ProviderEvent) string { return "provider.changed" }

// Write captures the scheduler event and payload without writing database rows.
func (e *supplierEndpointEventsFixture) Write(_ context.Context, _ postgresinfra.Executor, event ProviderEvent, _ *int64, _ *int64, payload any) error {
	e.event = event
	e.payload = payload
	e.writeCount++
	return nil
}

// GroupPayload returns an unused nil payload for event setup.
func (*supplierEndpointEventsFixture) GroupPayload([]int64) any { return nil }

// SyncOne does nothing because these tests update a provider batch.
func (*supplierEndpointEventsFixture) SyncOne(context.Context, int64) {}

// SyncMany captures provider IDs refreshed after the transaction commits.
func (e *supplierEndpointEventsFixture) SyncMany(_ context.Context, ids []int64) {
	e.syncedIDs = append([]int64(nil), ids...)
}

// Drop does nothing because neither test deletes a provider.
func (*supplierEndpointEventsFixture) Drop(context.Context, int64) {}

// TestSupplierPresetEndpointUpdatePropagatesProviderCredentials verifies that one matching provider updates while unrelated API keys remain excluded.
// It also checks the scheduler event and post-commit snapshot refresh.
func TestSupplierPresetEndpointUpdatePropagatesProviderCredentials(t *testing.T) {
	const (
		supplierID     = int64(42)
		oldBaseURL     = "https://relay.example.test/v1"
		newBaseURL     = "https://updated-relay.example.test/v1"
		providerAPIKey = "supplier-key"
	)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	events := &supplierEndpointEventsFixture{}
	providerStore := NewProviderStore(client, db, ProviderStoreOptions{Events: events})
	store := &supplierPresetStore{exec: db, providerStore: providerStore}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT base_url").
		WithArgs(supplierID).
		WillReturnRows(sqlmock.NewRows([]string{"base_url"}).AddRow(oldBaseURL))
	mock.ExpectQuery("SELECT id, platform, credentials ->> 'api_key'").
		WithArgs(oldBaseURL, providercore.ProviderTypeAPIKey, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "api_key"}).
			AddRow(int64(9), providercore.PlatformOpenAI, providerAPIKey).
			AddRow(int64(10), providercore.PlatformOpenAI, "unrelated-key").
			AddRow(int64(11), providercore.PlatformOpenAI, nil).
			AddRow(int64(12), providercore.PlatformKimi, providerAPIKey))
	mock.ExpectExec(`(?s)WITH endpoint_updates AS.*jsonb_each\(credentials -> 'api_base_urls'\).*`).
		WithArgs(sqlmock.AnyArg(), oldBaseURL, newBaseURL).
		WillReturnResult(sqlmock.NewResult(0, 1))
	createdAt := time.Unix(1, 0)
	updatedAt := time.Unix(2, 0)
	mock.ExpectQuery("UPDATE provider_supplier_presets AS supplier").
		WithArgs(supplierID, "Relay", newBaseURL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "base_url", "created_at", "updated_at", "keys"}).
			AddRow(supplierID, "Relay", newBaseURL, createdAt, updatedAt, []byte("[]")))
	mock.ExpectCommit()

	result, err := store.UpdateWithProviderEndpoints(context.Background(), providercore.SupplierPreset{
		ID:      supplierID,
		Name:    "Relay",
		BaseURL: oldBaseURL,
	}, providercore.SupplierPresetInput{
		Name:    "Relay",
		BaseURL: newBaseURL,
	}, []providercore.SupplierEndpointKey{{Platform: providercore.PlatformOpenAI, APIKey: providerAPIKey}})

	require.NoError(t, err)
	require.Equal(t, newBaseURL, result.BaseURL)
	require.Equal(t, ProviderBulkChanged, events.event)
	require.Equal(t, 1, events.writeCount)
	require.Equal(t, map[string]any{"provider_ids": []int64{9}}, events.payload)
	require.Equal(t, []int64{9}, events.syncedIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSupplierKeyRotationPropagatesProviderCredentials verifies that the
// encrypted supplier key, matching provider credentials, and scheduler event
// commit together before provider snapshots are refreshed.
func TestSupplierKeyRotationPropagatesProviderCredentials(t *testing.T) {
	const (
		supplierID    = int64(42)
		keyID         = int64(7)
		baseURL       = "https://relay.example.test/v1"
		oldAPIKey     = "old-supplier-key"
		newAPIKey     = "rotated-supplier-key"
		oldCiphertext = "encrypted-old-supplier-key"
		newCiphertext = "encrypted-rotated-supplier-key"
	)
	currentKey := providercore.StoredSupplierKey{
		SupplierKey: providercore.SupplierKey{
			ID:       keyID,
			Name:     "Primary",
			Platform: providercore.PlatformOpenAI,
			Protocol: capability.ProtocolOpenAIResponses,
		},
		Ciphertext: oldCiphertext,
	}
	replacementKey := providercore.StoredSupplierKey{
		SupplierKey: providercore.SupplierKey{
			ID:       keyID,
			Name:     "Primary",
			Platform: providercore.PlatformOpenAI,
			Protocol: capability.ProtocolOpenAIResponses,
		},
		Ciphertext: newCiphertext,
	}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	events := &supplierEndpointEventsFixture{}
	providerStore := NewProviderStore(client, db, ProviderStoreOptions{Events: events})
	store := &supplierPresetStore{exec: db, providerStore: providerStore}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT supplier.base_url, key.id").
		WithArgs(supplierID, keyID).
		WillReturnRows(sqlmock.NewRows([]string{"base_url", "id", "name", "platform", "protocol", "ciphertext"}).
			AddRow(baseURL, keyID, currentKey.Name, currentKey.Platform, currentKey.Protocol, oldCiphertext))
	mock.ExpectQuery("SELECT id, platform, credentials ->> 'api_key'").
		WithArgs(baseURL, providercore.ProviderTypeAPIKey, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform", "api_key"}).
			AddRow(int64(9), providercore.PlatformOpenAI, oldAPIKey).
			AddRow(int64(10), providercore.PlatformOpenAI, "manually-replaced-key").
			AddRow(int64(11), providercore.PlatformAnthropic, oldAPIKey))
	mock.ExpectExec("WITH credential_updates AS").
		WithArgs(sqlmock.AnyArg(), newAPIKey, baseURL, oldAPIKey, providercore.PlatformOpenAI, providercore.ProviderTypeAPIKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("UPDATE provider_supplier_keys").
		WithArgs(supplierID, keyID, replacementKey.Name, replacementKey.Platform, replacementKey.Protocol, newCiphertext).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "protocol"}).
			AddRow(keyID, replacementKey.Name, replacementKey.Platform, replacementKey.Protocol))
	mock.ExpectCommit()

	result, err := store.UpdateKeyWithProviderCredentials(context.Background(),
		providercore.SupplierKeyReference{SupplierID: supplierID, KeyID: keyID},
		replacementKey,
		providercore.SupplierKeyRotation{
			CurrentKey:        currentKey,
			CurrentBaseURL:    baseURL,
			Previous:          providercore.SupplierEndpointKey{Platform: providercore.PlatformOpenAI, APIKey: oldAPIKey},
			ReplacementAPIKey: newAPIKey,
		},
	)

	require.NoError(t, err)
	require.Equal(t, keyID, result.ID)
	require.Equal(t, ProviderBulkChanged, events.event)
	require.Equal(t, 1, events.writeCount)
	require.Equal(t, map[string]any{"provider_ids": []int64{9}}, events.payload)
	require.Equal(t, []int64{9}, events.syncedIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSupplierKeyRotationRejectsStaleSnapshot verifies that a key edit racing
// with another administrator stops before provider matching and rolls back.
func TestSupplierKeyRotationRejectsStaleSnapshot(t *testing.T) {
	const (
		supplierID = int64(42)
		keyID      = int64(7)
		baseURL    = "https://relay.example.test/v1"
	)
	currentKey := providercore.StoredSupplierKey{
		SupplierKey: providercore.SupplierKey{
			ID:       keyID,
			Name:     "Primary",
			Platform: providercore.PlatformOpenAI,
			Protocol: capability.ProtocolOpenAIResponses,
		},
		Ciphertext: "encrypted-current-supplier-key",
	}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	providerStore := NewProviderStore(client, db, ProviderStoreOptions{})
	store := &supplierPresetStore{exec: db, providerStore: providerStore}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT supplier.base_url, key.id").
		WithArgs(supplierID, keyID).
		WillReturnRows(sqlmock.NewRows([]string{"base_url", "id", "name", "platform", "protocol", "ciphertext"}).
			AddRow(baseURL, keyID, "Renamed concurrently", currentKey.Platform, currentKey.Protocol, currentKey.Ciphertext))
	mock.ExpectRollback()

	_, err = store.UpdateKeyWithProviderCredentials(context.Background(),
		providercore.SupplierKeyReference{SupplierID: supplierID, KeyID: keyID},
		currentKey,
		providercore.SupplierKeyRotation{
			CurrentKey:        currentKey,
			CurrentBaseURL:    baseURL,
			Previous:          providercore.SupplierEndpointKey{Platform: currentKey.Platform, APIKey: "old-supplier-key"},
			ReplacementAPIKey: "rotated-supplier-key",
		},
	)

	require.ErrorIs(t, err, providercore.ErrSupplierKeyChanged)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSupplierPresetEndpointUpdateRejectsStaleAddress verifies that a concurrent supplier edit is detected after the update transaction locks its row.
// The method stops before provider matching, preserves the newer endpoint, and rolls back its owned transaction.
func TestSupplierPresetEndpointUpdateRejectsStaleAddress(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	providerStore := NewProviderStore(client, db, ProviderStoreOptions{})
	store := &supplierPresetStore{exec: db, providerStore: providerStore}

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT base_url").
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"base_url"}).AddRow("https://concurrent-relay.example.test/v1"))
	mock.ExpectRollback()

	_, err = store.UpdateWithProviderEndpoints(context.Background(), providercore.SupplierPreset{
		ID:      42,
		Name:    "Relay",
		BaseURL: "https://relay.example.test/v1",
	}, providercore.SupplierPresetInput{
		Name:    "Relay",
		BaseURL: "https://updated-relay.example.test/v1",
	}, []providercore.SupplierEndpointKey{{Platform: providercore.PlatformOpenAI, APIKey: "supplier-key"}})

	require.ErrorIs(t, err, providercore.ErrSupplierPresetChanged)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSupplierPresetStoreListKeyUsageCandidatesReturnsEncryptedSnapshots verifies that usage inspection reads current supplier and key snapshots.
// It checks the selected metadata and ciphertext columns without exposing secrets through the administrator response model.
func TestSupplierPresetStoreListKeyUsageCandidatesReturnsEncryptedSnapshots(t *testing.T) {
	const (
		supplierID = int64(42)
		keyID      = int64(7)
		baseURL    = "https://relay.example.test/v1"
		ciphertext = "authenticated-ciphertext"
	)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := &supplierPresetStore{exec: db}
	mock.ExpectQuery("SELECT supplier\\.id, supplier\\.base_url, key\\.id").
		WillReturnRows(sqlmock.NewRows([]string{"supplier_id", "base_url", "key_id", "name", "platform", "protocol", "ciphertext"}).
			AddRow(supplierID, baseURL, keyID, "Primary", providercore.PlatformOpenAI, capability.ProtocolOpenAIResponses, ciphertext))

	values, err := store.ListKeyUsageCandidates(context.Background())

	require.NoError(t, err)
	require.Equal(t, []providercore.SupplierKeyUsageCandidate{{
		SupplierID: supplierID,
		BaseURL:    baseURL,
		Key: providercore.StoredSupplierKey{
			SupplierKey: providercore.SupplierKey{
				ID:       keyID,
				Name:     "Primary",
				Platform: providercore.PlatformOpenAI,
				Protocol: capability.ProtocolOpenAIResponses,
			},
			Ciphertext: ciphertext,
		},
	}}, values)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSupplierPresetStoreListProviderKeyUsageMatchesCredentials verifies that candidate provider rows match decrypted key identities in application memory.
// Multiple providers appear for one key, while a provider with another credential remains excluded from every key result.
func TestSupplierPresetStoreListProviderKeyUsageMatchesCredentials(t *testing.T) {
	const (
		baseURL  = "https://relay.example.test/v1"
		usedKey  = "test-used-key"
		otherKey = "test-other-key"
	)
	usedReference := providercore.SupplierKeyReference{SupplierID: 42, KeyID: 7}
	unusedReference := providercore.SupplierKeyReference{SupplierID: 42, KeyID: 8}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := &supplierPresetStore{exec: db}
	mock.ExpectQuery("WITH endpoints AS").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), providercore.ProviderTypeAPIKey).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "base_url", "api_key"}).
			AddRow(int64(21), "Primary", providercore.PlatformOpenAI, baseURL, usedKey).
			AddRow(int64(22), "Backup", providercore.PlatformOpenAI, baseURL, usedKey).
			AddRow(int64(23), "Other credential", providercore.PlatformOpenAI, baseURL, otherKey))

	values, err := store.ListProviderKeyUsage(context.Background(), []providercore.SupplierKeyUsageLookup{
		{Reference: usedReference, BaseURL: baseURL, Platform: providercore.PlatformOpenAI, APIKey: usedKey},
		{Reference: unusedReference, BaseURL: baseURL, Platform: providercore.PlatformOpenAI, APIKey: "unmatched-key"},
	})

	require.NoError(t, err)
	require.Equal(t, []providercore.SupplierKeyUsage{
		{
			Reference: usedReference,
			Providers: []providercore.SupplierKeyProvider{
				{ID: 21, Name: "Primary"},
				{ID: 22, Name: "Backup"},
			},
		},
		{Reference: unusedReference},
	}, values)
	require.NoError(t, mock.ExpectationsWereMet())
}
