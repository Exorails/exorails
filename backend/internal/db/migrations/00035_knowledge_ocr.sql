-- +goose Up

-- OCR of scanned PDFs in the document index (internal/ocr): a plan feature,
-- on for the paid plans at launch (Team, Enterprise, and the legacy Pro;
-- Admin → Plans changes it), and what it costs per organization and day,
-- next to the embeddings.
update plan_definitions set features = features || '{"ocr": true}'::jsonb where code in ('pro', 'team', 'enterprise');
update plan_definitions set features = features || '{"ocr": false}'::jsonb where code = 'free';
alter table knowledge_usage
  add column ocr_tokens bigint not null default 0,
  add column ocr_docs integer not null default 0;

-- +goose Down
alter table knowledge_usage drop column ocr_tokens, drop column ocr_docs;
update plan_definitions set features = features - 'ocr';
