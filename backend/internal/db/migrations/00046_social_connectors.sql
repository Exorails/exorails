-- +goose Up

-- LinkedIn, Meta (Facebook, Instagram, Meta Ads) and X as connectors the
-- gateway runs itself, on the customer's own developer app and keys
-- (docs/social-connectors-plan.md). Every tool is exposed; ads are created
-- paused and activated only with the daily budget the customer states.
insert into catalog_entries (id, name, description, url, transport, auth_mode, secret_name, secret_hint, icon, icon_url, mono, docs_url, website_url, verified, active, sort, kind, connector, auth_locked, oauth_issuer, oauth_dcr)
values
  ('linkedin', 'LinkedIn', 'Post as yourself or your company Pages, comment, react, read Page and post statistics, with your own LinkedIn app''s token.',
   '', 'http', 'connector', 'LINKEDIN_CREDENTIALS', 'Access token from LinkedIn''s token generator for your own app (optional: refresh token, client ID and secret)', 'linkedin', null, 'In', 'https://exorails.net/docs/connectors/linkedin', 'https://www.linkedin.com', true, true, 20, 'connector', 'linkedin', true, null, null),
  ('linkedin_ads', 'LinkedIn Ads', 'Campaign groups, campaigns, creatives, targeting and analytics of your LinkedIn ad accounts. Created paused, activated only when you ask, with your daily budget.',
   '', 'http', 'connector', 'LINKEDIN_ADS_CREDENTIALS', 'Access token from LinkedIn''s token generator, app with the Advertising API (optional: refresh token, client ID and secret)', 'linkedin', null, 'La', 'https://exorails.net/docs/connectors/linkedin#linkedin-ads-tools', 'https://business.linkedin.com/marketing-solutions/ads', true, true, 21, 'connector', 'linkedin_ads', true, null, null),
  ('facebook', 'Facebook', 'Publish on your Facebook Pages, answer comments and Messenger conversations, read Page and post insights, with your own Meta token.',
   '', 'http', 'connector', 'META_CREDENTIALS', 'System user access token (EAA…) of your own Meta app and, optionally, its app secret', 'facebook', null, 'Fb', 'https://exorails.net/docs/connectors/meta#facebook', 'https://www.facebook.com', true, true, 22, 'connector', 'facebook', true, null, null),
  ('instagram', 'Instagram', 'Publish images, carousels, reels and stories on your Instagram professional accounts, answer comments and messages, read insights.',
   '', 'http', 'connector', 'META_CREDENTIALS', 'System user access token (EAA…) of your own Meta app and, optionally, its app secret', 'instagram', null, 'Ig', 'https://exorails.net/docs/connectors/meta#instagram', 'https://www.instagram.com', true, true, 23, 'connector', 'instagram', true, null, null),
  ('meta_ads', 'Meta Ads', 'Insights, campaigns, ad sets, ads, creatives and audiences of your Meta ad accounts. Created paused, activated only when you ask, with your daily budget.',
   '', 'http', 'connector', 'META_CREDENTIALS', 'System user access token (EAA…) with the ad accounts assigned and, optionally, the app secret', 'meta', null, 'Ma', 'https://exorails.net/docs/connectors/meta#meta-ads', 'https://www.facebook.com/business/ads', true, true, 24, 'connector', 'meta_ads', true, null, null),
  ('x', 'X', 'Post, reply, thread, search, read mentions, timelines and metrics, like, repost, bookmark and message on X with your own developer app''s keys.',
   '', 'http', 'connector', 'X_API_KEYS', 'API key and secret, access token and secret of your own X developer app', 'x', null, 'X', 'https://exorails.net/docs/connectors/x', 'https://x.com', true, true, 25, 'connector', 'x', true, null, null),
  ('x_ads', 'X Ads', 'Campaigns, line items, promoted posts, targeting and statistics of your X ad accounts. Created paused, activated only when you ask, with your daily budget.',
   '', 'http', 'connector', 'X_API_KEYS', 'API key and secret, access token and secret of your X app with Ads API access', 'x', null, 'Xa', 'https://exorails.net/docs/connectors/x#x-ads-keys', 'https://ads.x.com', true, true, 26, 'connector', 'x_ads', true, null, null)
on conflict (id) do update set
  kind = 'connector', connector = excluded.connector, name = excluded.name, description = excluded.description, url = '', auth_mode = excluded.auth_mode,
  secret_name = excluded.secret_name, secret_hint = excluded.secret_hint, icon = excluded.icon, icon_url = excluded.icon_url, logo = null, logo_type = null, logo_tried_at = null, mono = excluded.mono, docs_url = excluded.docs_url,
  website_url = excluded.website_url, verified = true, active = true, sort = excluded.sort, auth_locked = true,
  oauth_issuer = excluded.oauth_issuer, oauth_dcr = excluded.oauth_dcr, updated_at = now();

-- +goose Down
delete from catalog_entries where source = 'manual' and id in ('linkedin', 'linkedin_ads', 'facebook', 'instagram', 'meta_ads', 'x', 'x_ads');
