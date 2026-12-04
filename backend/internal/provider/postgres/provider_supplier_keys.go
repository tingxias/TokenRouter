package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/lib/pq"

	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
)

// provider_supplier_keys.go writes encrypted supplier credentials and resolves
// their current shared endpoint for provider creation. The metadata projection
// omits ciphertext on writes and only the scoped resolve query reads it. That
// lookup joins the supplier and key in one statement so a concurrent edit cannot
// pair a secret from one snapshot with the endpoint from a separate read.
//
// Batch insertion uses one statement so a duplicate name or invalid supplier
// leaves every submitted key unsaved. On edit PostgreSQL preserves the currently
// stored ciphertext when no replacement is supplied, even if another editor
// rotated the credential after the form loaded.

// AddKeys inserts a validated batch using one SQL write. A missing supplier
// or duplicate name rejects the entire statement. Its result exposes only the
// key identities and labels needed by the administrator form.
func (s *supplierPresetStore) AddKeys(ctx context.Context, supplierID int64, keys []providercore.StoredSupplierKey) ([]providercore.SupplierKey, error) {
	names := make([]string, 0, len(keys))
	platforms := make([]string, 0, len(keys))
	protocols := make([]string, 0, len(keys))
	ciphertexts := make([]string, 0, len(keys))
	for _, key := range keys {
		names = append(names, key.Name)
		platforms = append(platforms, key.Platform)
		protocols = append(protocols, string(key.Protocol))
		ciphertexts = append(ciphertexts, key.Ciphertext)
	}
	// Use one statement for all rows so either the uniqueness and ownership
	// constraints admit the entire batch or no credential becomes available.
	rows, err := s.exec.QueryContext(ctx, `
		INSERT INTO provider_supplier_keys (supplier_id, name, platform, protocol, ciphertext)
		SELECT $1, key.name, key.platform, key.protocol, key.ciphertext
		FROM unnest($2::text[], $3::text[], $4::text[], $5::text[]) AS key(name, platform, protocol, ciphertext)
		RETURNING id, name, platform, protocol
	`, supplierID, pq.Array(names), pq.Array(platforms), pq.Array(protocols), pq.Array(ciphertexts))
	if err != nil {
		return nil, supplierKeyStoreError(err)
	}
	defer func() { _ = rows.Close() }()
	values := make([]providercore.SupplierKey, 0, len(keys))
	for rows.Next() {
		var value providercore.SupplierKey
		if err := rows.Scan(&value.ID, &value.Name, &value.Platform, &value.Protocol); err != nil {
			return nil, supplierKeyStoreError(err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, supplierKeyStoreError(err)
	}
	return values, nil
}

// UpdateKey edits metadata and optionally the ciphertext under the same scoped
// identity. Omitted ciphertext keeps the database's current value without a
// read-before-write window that could lose concurrent rotations.
func (s *supplierPresetStore) UpdateKey(ctx context.Context, ref providercore.SupplierKeyReference, key providercore.StoredSupplierKey) (*providercore.SupplierKey, error) {
	// Let the row update read its own ciphertext when a replacement is omitted,
	// so metadata edits cannot roll back a credential another request has rotated.
	rows, err := s.exec.QueryContext(ctx, `
		UPDATE provider_supplier_keys
		SET name = $3, platform = $4, protocol = $5, ciphertext = COALESCE(NULLIF($6, ''), ciphertext)
		WHERE supplier_id = $1 AND id = $2
		RETURNING id, name, platform, protocol
	`, ref.SupplierID, ref.KeyID, key.Name, key.Platform, key.Protocol, key.Ciphertext)
	if err != nil {
		return nil, supplierKeyStoreError(err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, supplierKeyStoreError(err)
		}
		return nil, providercore.ErrSupplierKeyNotFound
	}
	var value providercore.SupplierKey
	if err := rows.Scan(&value.ID, &value.Name, &value.Platform, &value.Protocol); err != nil {
		return nil, supplierKeyStoreError(err)
	}
	return &value, supplierKeyStoreError(rows.Close())
}

// DeleteKey removes one key under its supplier and reports absent pairs.
func (s *supplierPresetStore) DeleteKey(ctx context.Context, ref providercore.SupplierKeyReference) error {
	result, err := s.exec.ExecContext(ctx, `DELETE FROM provider_supplier_keys WHERE supplier_id = $1 AND id = $2`, ref.SupplierID, ref.KeyID)
	if err != nil {
		return supplierKeyStoreError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return supplierKeyStoreError(err)
	}
	if affected == 0 {
		return providercore.ErrSupplierKeyNotFound
	}
	return nil
}

// ReadKey retrieves one key and its current supplier endpoint in one query.
// The returned ciphertext is for server-side resolution. A missing supplier
// or a key owned by another supplier returns the same not-found error.
func (s *supplierPresetStore) ReadKey(ctx context.Context, ref providercore.SupplierKeyReference) (providercore.StoredSupplierKey, string, error) {
	rows, err := s.exec.QueryContext(ctx, `
		SELECT key.id, key.name, key.platform, key.protocol, key.ciphertext, supplier.base_url
		FROM provider_supplier_keys AS key
		JOIN provider_supplier_presets AS supplier ON supplier.id = key.supplier_id
		WHERE key.supplier_id = $1 AND key.id = $2
	`, ref.SupplierID, ref.KeyID)
	if err != nil {
		return providercore.StoredSupplierKey{}, "", supplierKeyStoreError(err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return providercore.StoredSupplierKey{}, "", supplierKeyStoreError(err)
		}
		return providercore.StoredSupplierKey{}, "", providercore.ErrSupplierKeyNotFound
	}
	var key providercore.StoredSupplierKey
	var baseURL string
	if err := rows.Scan(&key.ID, &key.Name, &key.Platform, &key.Protocol, &key.Ciphertext, &baseURL); err != nil {
		return providercore.StoredSupplierKey{}, "", supplierKeyStoreError(err)
	}
	return key, baseURL, supplierKeyStoreError(rows.Close())
}

// supplierKeyStoreError translates ownership and uniqueness violations into
// domain errors. Other database errors are retained for server diagnostics,
// and a nil error remains nil.
func supplierKeyStoreError(err error) error {
	if err == nil {
		return nil
	}
	if pg, ok := errors.AsType[*pq.Error](err); ok {
		switch {
		case pg.Code == "23505" && pg.Constraint == "provider_supplier_keys_name_key":
			return providercore.ErrSupplierKeyConflict
		case pg.Code == "23503" && pg.Constraint == "provider_supplier_keys_supplier_fk":
			return providercore.ErrSupplierPresetNotFound
		}
	}
	return fmt.Errorf("access provider supplier key: %w", err)
}
