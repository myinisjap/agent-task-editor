-- Revert claude-sonnet-5 only while it still holds the values 119 set.
UPDATE model_pricing
SET input_per_1m = 3, output_per_1m = 15, cached_input_per_1m = 0.30, cache_write_input_per_1m = 3.75
WHERE model = 'claude-sonnet-5'
  AND input_per_1m = 2 AND output_per_1m = 10 AND cached_input_per_1m = 0.20 AND cache_write_input_per_1m = 2.50;

-- Delete each inserted row only while it still holds the seeded values.
DELETE FROM model_pricing WHERE model = 'claude-sonnet-4-6' AND input_per_1m = 3    AND output_per_1m = 15   AND cached_input_per_1m = 0.30 AND cache_write_input_per_1m = 3.75;
DELETE FROM model_pricing WHERE model = 'claude-opus-4-6'   AND input_per_1m = 5    AND output_per_1m = 25   AND cached_input_per_1m = 0.50 AND cache_write_input_per_1m = 6.25;
DELETE FROM model_pricing WHERE model = 'claude-opus-4-7'   AND input_per_1m = 5    AND output_per_1m = 25   AND cached_input_per_1m = 0.50 AND cache_write_input_per_1m = 6.25;
DELETE FROM model_pricing WHERE model = 'claude-opus-4-8'   AND input_per_1m = 5    AND output_per_1m = 25   AND cached_input_per_1m = 0.50 AND cache_write_input_per_1m = 6.25;
DELETE FROM model_pricing WHERE model = 'claude-sonnet-5-5' AND input_per_1m = 2    AND output_per_1m = 10   AND cached_input_per_1m = 0.10 AND cache_write_input_per_1m = 2.50;
DELETE FROM model_pricing WHERE model = 'claude-sonnet-5-6' AND input_per_1m = 2    AND output_per_1m = 10   AND cached_input_per_1m = 0.10 AND cache_write_input_per_1m = 2.50;
DELETE FROM model_pricing WHERE model = 'claude-opus-5'     AND input_per_1m = 5    AND output_per_1m = 25   AND cached_input_per_1m = 0.50 AND cache_write_input_per_1m = 6.25;
DELETE FROM model_pricing WHERE model = 'claude-opus-5-5'   AND input_per_1m = 4    AND output_per_1m = 20   AND cached_input_per_1m = 0.20 AND cache_write_input_per_1m = 5;
DELETE FROM model_pricing WHERE model = 'claude-opus-5-6'   AND input_per_1m = 4    AND output_per_1m = 20   AND cached_input_per_1m = 0.20 AND cache_write_input_per_1m = 5;
DELETE FROM model_pricing WHERE model = 'claude-fable-5'    AND input_per_1m = 10   AND output_per_1m = 50   AND cached_input_per_1m = 1    AND cache_write_input_per_1m = 12.50;
DELETE FROM model_pricing WHERE model = 'claude-fable-5-1'  AND input_per_1m = 10   AND output_per_1m = 50   AND cached_input_per_1m = 0.25 AND cache_write_input_per_1m = 12.50;
DELETE FROM model_pricing WHERE model = 'claude-fable-5-2'  AND input_per_1m = 8    AND output_per_1m = 40   AND cached_input_per_1m = 0.20 AND cache_write_input_per_1m = 10;
DELETE FROM model_pricing WHERE model = 'claude-haiku-5-5'  AND input_per_1m = 0.50 AND output_per_1m = 2.50 AND cached_input_per_1m = 0.05 AND cache_write_input_per_1m = 0.625;
