package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lib/pq"

	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
)

// provider_supplier_presets.go stores the name and endpoint shared by a
// supplier's named keys. Metadata reads include the available key choices in
// display order and keep encrypted credentials out of supplier CRUD results.

const (
	// Supplier queries share a column order and explicitly project selectable
	// key metadata so listing the directory never fetches ciphertext.
	supplierPresetColumns = `id, name, base_url, created_at, updated_at`
	supplierKeyMetadata   = `COALESCE((
		SELECT jsonb_agg(jsonb_build_object('id', id, 'name', name, 'platform', platform, 'protocol', protocol)
			ORDER BY lower(name), id)
		FROM provider_supplier_keys
		WHERE supplier_id = supplier.id
	), '[]'::jsonb)`
)

// supplierPresetStore persists supplier connection settings and encrypted keys.
type supplierPresetStore struct {
	exec postgresinfra.Executor // ProviderStore-owned SQL executor.
}

// NewSupplierPresetStore adapts the shared ProviderStore executor to the
// supplier preset repository. ProviderStore retains ownership of the SQL pool.
func NewSupplierPresetStore(store *ProviderStore) providercore.SupplierPresetStore {
	return &supplierPresetStore{exec: store.sql}
}

// List returns suppliers with their keys, ordered by case-insensitive name and ID.
func (s *supplierPresetStore) List(ctx context.Context) ([]providercore.SupplierPreset, error) {
	rows, err := s.exec.QueryContext(ctx, `
		SELECT `+supplierPresetColumns+`, `+supplierKeyMetadata+`
		FROM provider_supplier_presets AS supplier
		ORDER BY lower(name), id
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	values := make([]providercore.SupplierPreset, 0)
	for rows.Next() {
		value, err := scanSupplierPreset(rows)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// Create inserts one validated supplier with an empty set of keys. It maps
// case-insensitive name conflicts to the domain error used by supplier administration.
func (s *supplierPresetStore) Create(ctx context.Context, input providercore.SupplierPresetInput) (*providercore.SupplierPreset, error) {
	value, err := querySupplierPreset(ctx, s.exec, `
		INSERT INTO provider_supplier_presets (name, base_url)
		VALUES ($1, $2)
		RETURNING `+supplierPresetColumns+`, '[]'::jsonb
	`, input.Name, input.BaseURL)
	if err != nil {
		return nil, supplierPresetStoreError(err)
	}
	return &value, nil
}

// Update replaces editable supplier metadata and returns the available key
// choices from the same statement. An absent supplier returns a domain not-found error.
func (s *supplierPresetStore) Update(ctx context.Context, id int64, input providercore.SupplierPresetInput) (*providercore.SupplierPreset, error) {
	value, err := querySupplierPreset(ctx, s.exec, `
		UPDATE provider_supplier_presets AS supplier
		SET name = $2, base_url = $3, updated_at = NOW()
		WHERE id = $1
		RETURNING `+supplierPresetColumns+`, `+supplierKeyMetadata+`
	`, id, input.Name, input.BaseURL)
	if err != nil {
		return nil, supplierPresetStoreError(err)
	}
	return &value, nil
}

// Delete removes the supplier and its keys through the database foreign key.
// A missing supplier returns a domain not-found error so clients can refresh their list.
func (s *supplierPresetStore) Delete(ctx context.Context, id int64) error {
	result, err := s.exec.ExecContext(ctx, `DELETE FROM provider_supplier_presets WHERE id = $1`, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return providercore.ErrSupplierPresetNotFound
	}
	return nil
}

// querySupplierPreset scans a supplier returned by a single SQL write. An empty
// result means the targeted supplier was absent unless iteration reports a database error.
func querySupplierPreset(ctx context.Context, exec postgresinfra.Executor, query string, args ...any) (providercore.SupplierPreset, error) {
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return providercore.SupplierPreset{}, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return providercore.SupplierPreset{}, err
		}
		return providercore.SupplierPreset{}, providercore.ErrSupplierPresetNotFound
	}
	return scanSupplierPreset(rows)
}

// scanSupplierPreset decodes supplier metadata and the projected key list.
func scanSupplierPreset(row *sql.Rows) (providercore.SupplierPreset, error) {
	var value providercore.SupplierPreset
	var keys []byte
	if err := row.Scan(&value.ID, &value.Name, &value.BaseURL, &value.CreatedAt, &value.UpdatedAt, &keys); err != nil {
		return providercore.SupplierPreset{}, err
	}
	if err := json.Unmarshal(keys, &value.Keys); err != nil {
		return providercore.SupplierPreset{}, fmt.Errorf("decode supplier key metadata: %w", err)
	}
	return value, nil
}

// supplierPresetStoreError maps PostgreSQL's named uniqueness constraint to a
// stable provider-domain conflict. Other database errors retain their cause.
func supplierPresetStoreError(err error) error {
	if errors.Is(err, providercore.ErrSupplierPresetNotFound) {
		return err
	}
	if pg, ok := errors.AsType[*pq.Error](err); ok {
		if pg.Code == "23505" && pg.Constraint == "provider_supplier_presets_name_key" {
			return providercore.ErrSupplierPresetConflict
		}
	}
	return fmt.Errorf("persist provider supplier preset: %w", err)
}
