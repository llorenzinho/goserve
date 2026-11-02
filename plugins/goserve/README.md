# goserve (Claude Code / opencode plugin)

Skill `goserve-spa`: build React SPAs served by the
[goserve](https://github.com/llorenzinho/goserve) gateway, which also exposes
the APIs they use (GUser, the app's Go backend). It defines the gateway routes
(dev and production), scaffolds the SPA with a docker-compose dev stack where
the gateway serves the live build in front of real services, and the release
to GCS + goserve site config. It works with the `guser`, `goken`,
`go-cloud-run-scaffold`, `gotifier-client` and `blobster-client` skills.

## Install

Claude Code:

```
/plugin marketplace add llorenzinho/goserve
/plugin install goserve@goserve
```

opencode (and Claude Code without the marketplace), from a checkout of goserve:

```sh
task skill:install   # symlinks the skill into ~/.claude/skills and ~/.config/opencode/skills
```

The skill lives in `skills/goserve-spa/` (`SKILL.md`, `references/`,
`scripts/scaffold.sh`, `templates/`); the repository also links it from
`skills/goserve-spa` and `.opencode/skills/goserve-spa`.

## Develop the skill

`task skill:smoke` renders the templates (with and without a backend),
validates the generated gateway configs with goserve's config loader, checks
`docker compose config` and runs `pnpm install && pnpm typecheck && pnpm build`.
