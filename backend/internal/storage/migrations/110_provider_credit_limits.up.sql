ALTER TABLE provider_configs ADD COLUMN monthly_credit_limit_usd REAL;
ALTER TABLE provider_configs ADD COLUMN credit_reset_day INTEGER NOT NULL DEFAULT 1;
