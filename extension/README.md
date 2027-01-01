# The Outis form helper for Firefox

Experimental, and not signed or released yet. It types your details from Outis into a data broker's opt-out form. You check the form, do the CAPTCHA and press the site's own send button. What it may read, and when, is in [docs/security.md](../docs/security.md#the-firefox-plugin).

## Try it

1. In Firefox 140 or later, open `about:debugging#/runtime/this-firefox`, press **Load Temporary Add-on** and choose `manifest.json` in this folder. It is gone when Firefox closes.
2. Open the **Forms** page in Outis, press the plugin's button in the toolbar (it may be under the puzzle piece) and then **Connect**. Firefox asks about that one address. The page's note about the plugin goes away once it is connected.
3. Open a company there and press **Open and fill**.
4. On the form, press the plugin's button. Check what it filled in, do the rest and send the form.
5. Press the button again and then **I sent it**.

To try it without a real company, run `outis mcp --demo`. It prints the command that opens an Outis with made-up data, whose forms are on your own computer.

## Files

| File | Does |
|---|---|
| `fields.js` | Recognizes the fields of a form and fills them in. Runs in the company's page after you press the button |
| `places.js` | Decides whether a page is the form Outis expects |
| `background.js` | Keeps which Outis is connected and which tab belongs to which form |
| `outis-page.js` | Runs on Outis: hides the note on the Forms page, shows **Open and fill**, hands the details over, and sends the sheet's own **I sent it** |
| `panel.html`, `panel.css`, `panel.js` | The panel under the toolbar button |

Plain JavaScript without a build step: what Mozilla signs is what is here. `go test ./internal/browser -run 'TestPlugin|TestPanel'` runs it in Chrome against made-up forms, with `OUTIS_TEST_CHROME` naming the Chrome to use. Firefox itself is tried by hand.

`scripts/extension.sh dist` packs it. How to sign and release it is in [docs/outis-release.md](../docs/outis-release.md#the-firefox-plugin).
