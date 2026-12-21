# Blog drafts

The published site lives at https://logdy.dev/blog (a separate site). Files here
are the reviewed source of truth for a release post: the site repo can copy or
sync them. Publishing flow:

1. Draft the post here with `draft: true` in the front matter and the planned
   release version.
2. Keep every number grounded in `docs/performance.md` (the commit and machine
   that produced it) and every flag/endpoint verified against the tagged binary.
3. When the tag exists, flip `draft: false`, set the real date, publish on the
   site, and update the canonical URL here.
4. Upgrade notes are part of the post: a behaviour change a user can hit must
   be listed (defaults that clear data, wire fields that change meaning, auth
   changes).
