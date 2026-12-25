# Infinite Canvas embedded build

This directory is the production build of the Infinite Canvas web app
(`jinpanda11/infinite-canvas`, forked from `basketikun/infinite-canvas`, MIT).

It is embedded into the Sub2API binary and served at same-origin `/canvas/`.
Rebuild from the infinite-canvas fork with:

```sh
VITE_BASE=/canvas/ pnpm --filter @infinite-canvas/web build
```

Then copy `apps/web/dist/.` into this directory (keep `LICENSE` and this README).
