# `/model`

`Use: /model [provider] | /model <provider>/<model> [--global] | /model <number> | /model fav <list|add|remove>` — show or set the model for this conversation.

## Effects

1. Bare `/model` shows `Current: <provider>/<model>` (with `(context N)`
   when the window was reported), the configured providers, and (when
   configured) a numbered `Favorites:` section (max 5, sorted by ID).
2. `/model <provider>` lists that provider's models live (capped at 40 with
   an ellipsis note).
3. `/model <provider>/<model>` pins the conversation — live from the next
   turn, survives `/new`, changed only by setting another model. The pin
   resolves per turn: pin, then channel override, then profile default; a
   degraded link logs a warning and falls back instead of failing.
4. `/model <number>` pins the favorite with that ID. Favorites keep their IDs
   when others are added or removed; new favorites reuse the lowest unused
   ID. `/model fav list` shows them, `fav add <provider>/<model>` saves up to
   five, and `fav remove <provider>/<model>` (or its number) deletes one.
5. With `--global`, writes the acting profile's `model.provider` +
   `model.default` through the mediated config path (staged validation,
   last-known-good, one atomic commit), applies live via the reload applier
   on its next watcher tick, and pins the acting conversation. Runs under
   the per-profile writer fence.

## Lifespan

Pins are conversation-keyed and survive `/new`. `--global` persists in
`config.yaml`, independent of any session.

## Interactions

- Suggest `--global` only when the user wants the change to stick for every
  future conversation; otherwise the pin is the right scope.
- A mid-turn provider switch via CLI still completes the running turn on
  the old transport — the new routing takes effect next turn.

## Example

User: `/model`
Assistant: `Current: custom:fake/fake/model (context 32768). Configured: fake, other. Favorites: 1. fake/model (fake)`
User: `/model other/other-model --global`
Assistant: writes config, confirms `applied live`, pins this conversation too.

## Deny cases

- Unknown provider or model: rejected with the provider list, nothing
  pinned. Full favorites list: add rejected with a removal hint. `--global`
  under a scope that may not mutate is denied by the profile writer fence.
