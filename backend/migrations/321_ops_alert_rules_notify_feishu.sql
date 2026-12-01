-- Add an independent destination switch for Feishu group notifications.
ALTER TABLE ops_alert_rules
ADD COLUMN IF NOT EXISTS notify_feishu BOOLEAN NOT NULL DEFAULT true;
