-- +goose Up

-- The same skill, byte for byte, turns up in many repositories: forks and
-- copies with no stars of their own. One row per content keeps the
-- catalogue readable; the most starred publisher keeps it, its attachments
-- with it. Discovery walks the most starred repositories first, so the
-- canonical copy is the one that lands and later ones are refused.
delete from skills s
using skills k
where s.source = 'github' and k.source = 'github' and s.id <> k.id
  and lower(s.name) = lower(k.name) and md5(s.body) = md5(k.body)
  and (coalesce(s.stars, 0) < coalesce(k.stars, 0)
       or (coalesce(s.stars, 0) = coalesce(k.stars, 0) and s.created_at > k.created_at)
       or (coalesce(s.stars, 0) = coalesce(k.stars, 0) and s.created_at = k.created_at and s.id > k.id));

create unique index skills_github_content_key on skills (lower(name), md5(body)) where source = 'github';

-- +goose Down
drop index skills_github_content_key;
