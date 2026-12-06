package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lib/pq"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
)

// provider_supplier_presets.go stores the name and endpoint shared by a
// supplier's named keys. Metadata reads include the available key choices in
// display order and keep encrypted credentials out of supplier CRUD results.
// Usage reads compare decrypted supplier keys with provider credentials in
// memory because provider rows retain copied connection settings without a
// supplier-key reference. Address edits use the platform, decrypted API key,
// and previous root URL together. Protocol-specific endpoint copies change only
// when they still equal that previous URL, preserving provider overrides.
//
// The store locks the supplier and candidate provider rows before writing so a
// concurrent edit cannot be replaced using a stale address snapshot. Provider
// credentials, supplier metadata, and the scheduler event share one transaction.
// Locally owned transactions refresh runtime snapshots after commit, while an
// outer transaction leaves commit and publication timing with its caller.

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
	exec          postgresinfra.Executor // ProviderStore-owned SQL executor.
	providerStore *ProviderStore         // Transaction and scheduler integration for provider updates.
}

// NewSupplierPresetStore adapts the shared ProviderStore executor to the
// supplier preset repository. ProviderStore retains ownership of the SQL pool.
func NewSupplierPresetStore(store *ProviderStore) providercore.SupplierPresetStore {
	return &supplierPresetStore{exec: store.sql, providerStore: store}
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

// ListKeyUsageCandidates returns saved encrypted keys with their current shared
// endpoints for usage inspection.
// Callers decrypt each candidate in memory and omit usage when ciphertext cannot be authenticated.
func (s *supplierPresetStore) ListKeyUsageCandidates(ctx context.Context) ([]providercore.SupplierKeyUsageCandidate, error) {
	rows, err := s.exec.QueryContext(ctx, `
		SELECT supplier.id, supplier.base_url, key.id, key.name, key.platform, key.protocol, key.ciphertext
		FROM provider_supplier_presets AS supplier
		JOIN provider_supplier_keys AS key ON key.supplier_id = supplier.id
		ORDER BY supplier.id, key.id
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	values := make([]providercore.SupplierKeyUsageCandidate, 0)
	for rows.Next() {
		var value providercore.SupplierKeyUsageCandidate
		if err := rows.Scan(
			&value.SupplierID,
			&value.BaseURL,
			&value.Key.ID,
			&value.Key.Name,
			&value.Key.Platform,
			&value.Key.Protocol,
			&value.Key.Ciphertext,
		); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return values, nil
}

// ListProviderKeyUsage returns names for provider credentials matching each
// decrypted key lookup. Query parameters contain endpoint and platform filters.
// The application compares API keys after scanning the candidate rows.
func (s *supplierPresetStore) ListProviderKeyUsage(
	ctx context.Context,
	lookups []providercore.SupplierKeyUsageLookup,
) ([]providercore.SupplierKeyUsage, error) {
	if len(lookups) == 0 {
		return nil, nil
	}

	endpoints := make(map[[2]string]struct{}, len(lookups))
	matchingKeys := make(map[[3]string][]providercore.SupplierKeyReference, len(lookups))
	for _, lookup := range lookups {
		endpoints[[2]string{lookup.BaseURL, lookup.Platform}] = struct{}{}
		identity := [3]string{lookup.BaseURL, lookup.Platform, lookup.APIKey}
		matchingKeys[identity] = append(matchingKeys[identity], lookup.Reference)
	}
	baseURLs := make([]string, 0, len(endpoints))
	platforms := make([]string, 0, len(endpoints))
	for endpoint := range endpoints {
		baseURLs = append(baseURLs, endpoint[0])
		platforms = append(platforms, endpoint[1])
	}

	rows, err := s.exec.QueryContext(ctx, `
		WITH endpoints AS (
			SELECT * FROM unnest($1::text[], $2::text[]) AS endpoint(base_url, platform)
		)
		SELECT provider.id, provider.name, provider.platform,
			provider.credentials ->> 'base_url', provider.credentials ->> 'api_key'
		FROM providers AS provider
		JOIN endpoints
			ON endpoints.base_url = provider.credentials ->> 'base_url'
			AND endpoints.platform = provider.platform
		WHERE provider.deleted_at IS NULL AND provider.type = $3
		ORDER BY lower(provider.name), provider.id
	`, pq.Array(baseURLs), pq.Array(platforms), providercore.ProviderTypeAPIKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	usageByReference := make(map[providercore.SupplierKeyReference][]providercore.SupplierKeyProvider)
	for rows.Next() {
		var provider providercore.SupplierKeyProvider
		var platform, baseURL string
		var apiKey sql.NullString
		if err := rows.Scan(&provider.ID, &provider.Name, &platform, &baseURL, &apiKey); err != nil {
			return nil, err
		}
		if !apiKey.Valid {
			continue
		}
		references := matchingKeys[[3]string{baseURL, platform, apiKey.String}]
		for _, reference := range references {
			usageByReference[reference] = append(usageByReference[reference], provider)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	values := make([]providercore.SupplierKeyUsage, 0, len(lookups))
	for _, lookup := range lookups {
		values = append(values, providercore.SupplierKeyUsage{
			Reference: lookup.Reference,
			Providers: usageByReference[lookup.Reference],
		})
	}
	return values, nil
}

// Get returns one supplier and its selectable key metadata from the same query.
func (s *supplierPresetStore) Get(ctx context.Context, id int64) (*providercore.SupplierPreset, error) {
	value, err := querySupplierPreset(ctx, s.exec, `
		SELECT `+supplierPresetColumns+`, `+supplierKeyMetadata+`
		FROM provider_supplier_presets AS supplier
		WHERE id = $1
	`, id)
	if err != nil {
		return nil, supplierPresetStoreError(err)
	}
	return &value, nil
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

// UpdateWithProviderEndpoints updates a supplier address and returns its saved metadata.
// Callers provide the prior supplier snapshot and decrypted named keys, which are
// compared against provider rows without placing secret values in SQL parameters.
// The store locks and rechecks the old supplier address before locking candidate
// providers, then changes only root addresses and protocol slots that still equal
// the old URL.
//
// Provider credentials, supplier metadata, and the scheduler event share the
// caller's transaction or a transaction opened here. A locally owned transaction
// commits before runtime snapshots refresh, while an outer transaction leaves
// commit and publication timing to its owner. Read, write, event, or commit errors
// prevent a successful result, and deferred rollback discards unfinished local
// writes.
func (s *supplierPresetStore) UpdateWithProviderEndpoints(
	ctx context.Context,
	current providercore.SupplierPreset,
	input providercore.SupplierPresetInput,
	keys []providercore.SupplierEndpointKey,
) (*providercore.SupplierPreset, error) {
	if s.providerStore == nil || s.providerStore.client == nil {
		return nil, errors.New("provider storage is unavailable")
	}

	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	exec := s.exec
	var tx *dbent.Tx
	if contextTx != nil {
		exec = contextTx.Client()
	} else {
		var err error
		tx, err = s.providerStore.client.Tx(ctx)
		if err != nil {
			if !errors.Is(err, dbent.ErrTxStarted) {
				return nil, err
			}
			exec = s.providerStore.client
		}
		if tx != nil {
			// Keep supplier, provider, and outbox writes together so any persistence error rolls back the address change.
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			exec = tx.Client()
		}
	}

	var currentBaseURL string
	rows, err := exec.QueryContext(ctx, `
		SELECT base_url
		FROM provider_supplier_presets
		WHERE id = $1
		FOR UPDATE
	`, current.ID)
	if err != nil {
		return nil, err
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		return nil, providercore.ErrSupplierPresetNotFound
	}
	if err := rows.Scan(&currentBaseURL); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if currentBaseURL != current.BaseURL {
		return nil, providercore.ErrSupplierPresetChanged
	}

	providerIDs, err := supplierProviderIDs(ctx, exec, current.BaseURL, keys)
	if err != nil {
		return nil, err
	}
	if len(providerIDs) > 0 {
		result, err := exec.ExecContext(ctx, `
			WITH endpoint_updates AS (
				SELECT
					id,
					credentials AS previous_credentials,
					jsonb_set(
						CASE
							WHEN jsonb_typeof(credentials -> 'api_base_urls') = 'object' THEN
								jsonb_set(
									credentials,
									'{api_base_urls}',
									(
										SELECT COALESCE(
											jsonb_object_agg(
												endpoint.slot,
												CASE
													WHEN endpoint.value = to_jsonb($2::text) THEN to_jsonb($3::text)
													ELSE endpoint.value
												END
											),
											'{}'::jsonb
										)
										FROM jsonb_each(credentials -> 'api_base_urls') AS endpoint(slot, value)
									),
									true
								)
							ELSE credentials
						END,
						'{base_url}',
						to_jsonb($3::text),
						true
					) AS updated_credentials
				FROM providers
				WHERE id = ANY($1::bigint[])
					AND deleted_at IS NULL
					AND credentials ->> 'base_url' = $2
			)
			UPDATE providers AS provider
			SET
				credentials = endpoint_updates.updated_credentials,
				extra = CASE
					WHEN provider.platform IN ('openai', 'anthropic')
						AND provider.type = 'apikey'
						AND endpoint_updates.previous_credentials IS DISTINCT FROM endpoint_updates.updated_credentials
						AND (
							endpoint_updates.previous_credentials -> 'api_key'
								IS DISTINCT FROM endpoint_updates.updated_credentials -> 'api_key'
							OR NOT (
								`+OllamaCloudBaseURLMatchesSQL("endpoint_updates.previous_credentials ->> 'base_url'")+`
								AND `+OllamaCloudBaseURLMatchesSQL("endpoint_updates.updated_credentials ->> 'base_url'")+`
							)
						)
					THEN (COALESCE(provider.extra, '{}'::jsonb)
							- 'upstream_billing_probe'
							- 'upstream_billing_probe_enabled'
							- 'openai_long_context_billing_enabled')
						- 'ollama_cloud_usage_session'
						- 'ollama_cloud_usage_auto_refresh'
						- 'ollama_cloud_usage_snapshot'
					WHEN provider.platform IN ('kimi', 'zhipu', 'deepseek')
						AND provider.type = 'apikey'
						AND endpoint_updates.previous_credentials IS DISTINCT FROM endpoint_updates.updated_credentials
					THEN (COALESCE(provider.extra, '{}'::jsonb)
							- 'upstream_billing_probe'
							- 'upstream_billing_probe_enabled'
							- 'openai_long_context_billing_enabled')
						- 'cn_usage_monitor_snapshot'
					ELSE COALESCE(provider.extra, '{}'::jsonb)
						- 'upstream_billing_probe'
						- 'upstream_billing_probe_enabled'
						- 'openai_long_context_billing_enabled'
				END,
				updated_at = NOW()
			FROM endpoint_updates
			WHERE provider.id = endpoint_updates.id
		`, pq.Array(providerIDs), current.BaseURL, input.BaseURL)
		if err != nil {
			return nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected != int64(len(providerIDs)) {
			return nil, errors.New("supplier provider set changed during endpoint update")
		}
		// The scheduler learns about credential changes only when provider rows and their event commit together.
		if err := s.providerStore.enqueue(ctx, exec, ProviderBulkChanged, nil, nil, map[string]any{
			"provider_ids": providerIDs,
		}); err != nil {
			return nil, err
		}
	}

	value, err := querySupplierPreset(ctx, exec, `
		UPDATE provider_supplier_presets AS supplier
		SET name = $2, base_url = $3, updated_at = NOW()
		WHERE id = $1
		RETURNING `+supplierPresetColumns+`, `+supplierKeyMetadata+`
	`, current.ID, input.Name, input.BaseURL)
	if err != nil {
		return nil, supplierPresetStoreError(err)
	}
	if tx != nil {
		// Commit both configuration changes and the scheduler event before refreshing the runtime snapshot from durable state.
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	// A caller-owned transaction controls later publication. Locally committed updates refresh the matching snapshots here.
	if contextTx == nil && len(providerIDs) > 0 {
		s.providerStore.afterChanges(baseCtx, providerIDs)
	}
	return &value, nil
}

// UpdateKeyWithProviderCredentials rotates a named key and matching provider credentials.
// The supplier and key snapshot is locked and rechecked before matching providers by the
// old platform, secret, and shared endpoint. Provider writes and their scheduler event
// commit with the encrypted key replacement, then locally owned transactions refresh
// the committed provider snapshots.
func (s *supplierPresetStore) UpdateKeyWithProviderCredentials(
	ctx context.Context,
	ref providercore.SupplierKeyReference,
	key providercore.StoredSupplierKey,
	rotation providercore.SupplierKeyRotation,
) (*providercore.SupplierKey, error) {
	if s.providerStore == nil || s.providerStore.client == nil {
		return nil, errors.New("provider storage is unavailable")
	}

	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	exec := s.exec
	var tx *dbent.Tx
	if contextTx != nil {
		exec = contextTx.Client()
	} else {
		var err error
		tx, err = s.providerStore.client.Tx(ctx)
		if err != nil {
			if !errors.Is(err, dbent.ErrTxStarted) {
				return nil, err
			}
			exec = s.providerStore.client
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			exec = tx.Client()
		}
	}

	rows, err := exec.QueryContext(ctx, `
		SELECT supplier.base_url, key.id, key.name, key.platform, key.protocol, key.ciphertext
		FROM provider_supplier_presets AS supplier
		JOIN provider_supplier_keys AS key ON key.supplier_id = supplier.id
		WHERE supplier.id = $1 AND key.id = $2
		FOR UPDATE OF supplier, key
	`, ref.SupplierID, ref.KeyID)
	if err != nil {
		return nil, supplierKeyStoreError(err)
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, supplierKeyStoreError(err)
		}
		_ = rows.Close()
		return nil, providercore.ErrSupplierKeyNotFound
	}
	var baseURL string
	var current providercore.StoredSupplierKey
	if err := rows.Scan(
		&baseURL,
		&current.ID,
		&current.Name,
		&current.Platform,
		&current.Protocol,
		&current.Ciphertext,
	); err != nil {
		_ = rows.Close()
		return nil, supplierKeyStoreError(err)
	}
	if err := rows.Close(); err != nil {
		return nil, supplierKeyStoreError(err)
	}
	if baseURL != rotation.CurrentBaseURL ||
		!current.MatchesPersistedSnapshot(rotation.CurrentKey) ||
		rotation.Previous.Platform != rotation.CurrentKey.Platform {
		return nil, providercore.ErrSupplierKeyChanged
	}

	var providerIDs []int64
	if rotation.Previous.APIKey != rotation.ReplacementAPIKey {
		providerIDs, err = supplierProviderIDs(ctx, exec, rotation.CurrentBaseURL, []providercore.SupplierEndpointKey{
			rotation.Previous,
		})
		if err != nil {
			return nil, err
		}
	}
	if len(providerIDs) > 0 {
		result, err := exec.ExecContext(ctx, `
			WITH credential_updates AS (
				SELECT
					id,
					jsonb_set(
						COALESCE(credentials, '{}'::jsonb),
						'{api_key}',
						to_jsonb($2::text),
						true
					) AS updated_credentials
				FROM providers
				WHERE id = ANY($1::bigint[])
					AND deleted_at IS NULL
					AND type = $6
					AND platform = $5
					AND credentials ->> 'base_url' = $3
					AND credentials ->> 'api_key' = $4
			)
			UPDATE providers AS provider
			SET
				credentials = credential_updates.updated_credentials,
				extra = CASE
					WHEN provider.platform IN ('openai', 'anthropic')
						AND provider.type = 'apikey'
					THEN (COALESCE(provider.extra, '{}'::jsonb)
							- 'upstream_billing_probe'
							- 'upstream_billing_probe_enabled'
							- 'openai_long_context_billing_enabled')
						- 'ollama_cloud_usage_session'
						- 'ollama_cloud_usage_auto_refresh'
						- 'ollama_cloud_usage_snapshot'
					WHEN provider.platform IN ('kimi', 'zhipu', 'deepseek')
						AND provider.type = 'apikey'
					THEN (COALESCE(provider.extra, '{}'::jsonb)
							- 'upstream_billing_probe'
							- 'upstream_billing_probe_enabled'
							- 'openai_long_context_billing_enabled')
						- 'cn_usage_monitor_snapshot'
					ELSE COALESCE(provider.extra, '{}'::jsonb)
						- 'upstream_billing_probe'
						- 'upstream_billing_probe_enabled'
						- 'openai_long_context_billing_enabled'
				END,
				updated_at = NOW()
			FROM credential_updates
			WHERE provider.id = credential_updates.id
		`, pq.Array(providerIDs), rotation.ReplacementAPIKey, rotation.CurrentBaseURL,
			rotation.Previous.APIKey, rotation.Previous.Platform, providercore.ProviderTypeAPIKey)
		if err != nil {
			return nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected != int64(len(providerIDs)) {
			return nil, errors.New("supplier provider set changed during key update")
		}
		if err := s.providerStore.enqueue(ctx, exec, ProviderBulkChanged, nil, nil, map[string]any{
			"provider_ids": providerIDs,
		}); err != nil {
			return nil, err
		}
	}

	rows, err = exec.QueryContext(ctx, `
		UPDATE provider_supplier_keys
		SET name = $3, platform = $4, protocol = $5, ciphertext = $6
		WHERE supplier_id = $1 AND id = $2
		RETURNING id, name, platform, protocol
	`, ref.SupplierID, ref.KeyID, key.Name, key.Platform, key.Protocol, key.Ciphertext)
	if err != nil {
		return nil, supplierKeyStoreError(err)
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, supplierKeyStoreError(err)
		}
		_ = rows.Close()
		return nil, providercore.ErrSupplierKeyNotFound
	}
	var value providercore.SupplierKey
	if err := rows.Scan(&value.ID, &value.Name, &value.Platform, &value.Protocol); err != nil {
		_ = rows.Close()
		return nil, supplierKeyStoreError(err)
	}
	if err := rows.Close(); err != nil {
		return nil, supplierKeyStoreError(err)
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	if contextTx == nil && len(providerIDs) > 0 {
		s.providerStore.afterChanges(baseCtx, providerIDs)
	}
	return &value, nil
}

// supplierProviderIDs returns provider IDs whose platform, key, and endpoint match supplier credentials.
// Call it inside the endpoint update transaction so its row locks remain held through credential replacement.
// An empty key set returns no IDs and avoids locking unrelated provider rows.
func supplierProviderIDs(ctx context.Context, exec postgresinfra.Executor, baseURL string, keys []providercore.SupplierEndpointKey) ([]int64, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	matchingKeys := make(map[providercore.SupplierEndpointKey]struct{}, len(keys))
	platformSet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		matchingKeys[key] = struct{}{}
		platformSet[key.Platform] = struct{}{}
	}
	platforms := make([]string, 0, len(platformSet))
	for platform := range platformSet {
		platforms = append(platforms, platform)
	}

	rows, err := exec.QueryContext(ctx, `
		SELECT id, platform, credentials ->> 'api_key'
		FROM providers
		WHERE deleted_at IS NULL
			AND type = $2
			AND platform = ANY($3::text[])
			AND credentials ->> 'base_url' = $1
		FOR UPDATE
	`, baseURL, providercore.ProviderTypeAPIKey, pq.Array(platforms))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		var platform string
		var apiKey sql.NullString
		if err := rows.Scan(&id, &platform, &apiKey); err != nil {
			return nil, err
		}
		key := providercore.SupplierEndpointKey{Platform: platform, APIKey: apiKey.String}
		if _, ok := matchingKeys[key]; apiKey.Valid && ok {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return ids, nil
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
