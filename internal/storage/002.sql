ALTER TABLE items ADD COLUMN telegram_id INTEGER;
CREATE UNIQUE INDEX IF NOT EXISTS unique_message ON items(telegram_id) WHERE telegram_id IS NOT NULL;
PRAGMA user_version=2;
