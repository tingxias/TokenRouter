package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"

	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
)

// provider_supplier_presets.go stores public supplier connection metadata
// through the shared provider SQL executor. Reusing ProviderStore's executor
// keeps the new repository inside the provider storage boundary and the
// application's existing database and transaction ownership.

const supplierPresetColumns = `id, name, platform, base_url, created_at, updated_at`

// supplierPresetStore persists public provider connection presets.
type supplierPresetStore struct {
	exec postgresinfra.Executor // ProviderStore-owned SQL executor.
}

// NewSupplierPresetStore adapts the shared ProviderStore executor to the
// supplier preset repository. ProviderStore retains ownership of the SQL pool.
func NewSupplierPresetStore(store *ProviderStore) providercore.SupplierPresetStore {
	return &supplierPresetStore{exec: store.sql}
}

// List returns supplier presets ordered by case-insensitive name and ID.
func (s *supplierPresetStore) List(ctx context.Context) ([]providercore.SupplierPreset, error) {
	rows, err := s.exec.QueryContext(ctx, `
		SELECT `+supplierPresetColumns+`
		FROM provider_supplier_presets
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

// Create inserts one validated supplier preset and maps case-insensitive
// uniqueness conflicts to the provider domain error.
func (s *supplierPresetStore) Create(ctx context.Context, input providercore.SupplierPresetInput) (*providercore.SupplierPreset, error) {
	value, err := querySupplierPreset(ctx, s.exec, `
		INSERT INTO provider_supplier_presets (name, platform, base_url)
		VALUES ($1, $2, $3)
		RETURNING `+supplierPresetColumns+`
	`, input.Name, input.Platform, input.BaseURL)
	if err != nil {
		return nil, supplierPresetStoreError(err)
	}
	return &value, nil
}

// Update replaces editable metadata and returns the domain not-found result
// when the requested preset is absent.
func (s *supplierPresetStore) Update(ctx context.Context, id int64, input providercore.SupplierPresetInput) (*providercore.SupplierPreset, error) {
	value, err := querySupplierPreset(ctx, s.exec, `
		UPDATE provider_supplier_presets
		SET name = $2, platform = $3, base_url = $4, updated_at = NOW()
		WHERE id = $1
		RETURNING `+supplierPresetColumns+`
	`, id, input.Name, input.Platform, input.BaseURL)
	if err != nil {
		return nil, supplierPresetStoreError(err)
	}
	return &value, nil
}

// Delete removes one supplier preset and reports a missing ID explicitly.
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

// querySupplierPreset executes one RETURNING statement through the shared
// executor and scans its single supplier row.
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

// scanSupplierPreset assigns the shared select column order to one result.
func scanSupplierPreset(row *sql.Rows) (providercore.SupplierPreset, error) {
	var value providercore.SupplierPreset
	err := row.Scan(&value.ID, &value.Name, &value.Platform, &value.BaseURL, &value.CreatedAt, &value.UpdatedAt)
	return value, err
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
