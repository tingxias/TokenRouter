-- Permit the canonical 1.5K SKU used by per-image Grok pricing.
ALTER TABLE usage_logs
    DROP CONSTRAINT IF EXISTS usage_logs_image_billing_size_check;

ALTER TABLE usage_logs
    ADD CONSTRAINT usage_logs_image_billing_size_check
    CHECK (
        image_count <= 0
        OR billing_mode = 'video'
        OR COALESCE(video_count, 0) > 0
        OR (
            image_size IS NOT NULL
            AND image_size IN ('512', '1K', '1.5K', '2K', '4K', '8K', 'mixed')
        )
    ) NOT VALID;
