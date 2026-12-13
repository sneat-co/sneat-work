# Share image (`public/og.png`)

`og.html` is the source of the 1200×630 Open Graph image every page names by
default (`BaseLayout.astro`). Regenerate after editing it:

```sh
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless=new \
  --hide-scrollbars --virtual-time-budget=5000 --window-size=1200,630 \
  --screenshot=public/og.png "file://$PWD/scripts/og/og.html"
```

Run from `landings/`.
