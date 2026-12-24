-- Claude price refresh. The Go map modelPricing in
-- internal/agent/providers/pricing.go mirrors these rows; keep both in sync.
--
-- claude-sonnet-5 was seeded at 3/15 (the Sonnet 4 price); the published
-- price is 2/10/0.20 read/2.50 write. Update it only while it still holds
-- the old shipped values, so a price an operator edited is kept. UPDATE only:
-- a row an operator deleted is not added back.
UPDATE model_pricing
SET input_per_1m = 2, output_per_1m = 10, cached_input_per_1m = 0.20, cache_write_input_per_1m = 2.50
WHERE model = 'claude-sonnet-5'
  AND input_per_1m = 3 AND output_per_1m = 15
  AND (cached_input_per_1m IS NULL OR cached_input_per_1m = 0.30)
  AND (cache_write_input_per_1m IS NULL OR cache_write_input_per_1m = 3.75);

-- New model rows. ON CONFLICT DO NOTHING keeps any row that already exists
-- (an operator may have added their own). Cache write is the 5-minute write
-- price (1.25x input). claude-haiku-5-5 uses the higher (over 100K prompt
-- tokens) tier because the table has a single tier.
INSERT INTO model_pricing (model, input_per_1m, output_per_1m, cached_input_per_1m, cache_write_input_per_1m) VALUES
    ('claude-sonnet-4-6', 3,    15,   0.30, 3.75),
    ('claude-opus-4-6',   5,    25,   0.50, 6.25),
    ('claude-opus-4-7',   5,    25,   0.50, 6.25),
    ('claude-opus-4-8',   5,    25,   0.50, 6.25),
    ('claude-sonnet-5-5', 2,    10,   0.10, 2.50),
    ('claude-sonnet-5-6', 2,    10,   0.10, 2.50),
    ('claude-opus-5',     5,    25,   0.50, 6.25),
    ('claude-opus-5-5',   4,    20,   0.20, 5),
    ('claude-opus-5-6',   4,    20,   0.20, 5),
    ('claude-fable-5',    10,   50,   1,    12.50),
    ('claude-fable-5-1',  10,   50,   0.25, 12.50),
    ('claude-fable-5-2',  8,    40,   0.20, 10),
    ('claude-haiku-5-5',  0.50, 2.50, 0.05, 0.625)
ON CONFLICT (model) DO NOTHING;
