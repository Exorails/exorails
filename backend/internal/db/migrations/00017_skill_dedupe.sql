-- +goose Up

-- A repository can carry the same skill at several paths — a plugin copy, a
-- mirror for another agent. One catalogue row per (repository, name) is
-- enough; the shallowest path stays, its attachments with it.
delete from skills s
using skills k
where s.source = 'github' and k.source = 'github'
  and s.repository_url = k.repository_url and lower(s.name) = lower(k.name) and s.id <> k.id
  and (length(s.path) - length(replace(s.path, '/', '')) > length(k.path) - length(replace(k.path, '/', ''))
       or (length(s.path) - length(replace(s.path, '/', '')) = length(k.path) - length(replace(k.path, '/', '')) and s.path > k.path));

create unique index skills_github_repo_name_key on skills (repository_url, lower(name)) where source = 'github';

-- +goose Down
drop index skills_github_repo_name_key;
