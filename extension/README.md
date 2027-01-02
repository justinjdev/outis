# The Outis form helper for Firefox

Experimental. It types your details from Outis into a data broker's opt-out form. You check the form, do the CAPTCHA and press the site's own send button. What it may read, and when, is in [docs/security.md](../docs/security.md#the-firefox-plugin).

## Install it

In Firefox 140 or later on a computer, open `outis-forms-0.1.1.xpi` from its [release](https://github.com/justinjdev/outis/releases/tag/forms-plugin-v0.1.1). Mozilla signed it, so it stays installed, and Firefox finds later versions by itself. It needs Outis 0.5.0, which is not out yet, or an Outis built from `main`.

## Try it from this folder

1. In Firefox 140 or later, open `about:debugging#/runtime/this-firefox`, press **Load Temporary Add-on** and choose `manifest.json` in this folder. It is gone when Firefox closes.
2. Open the **Forms** page in Outis, press the plugin's button in the toolbar (it may be under the puzzle piece) and then **Connect**. Firefox asks about that one address. The page's note about the plugin goes away once it is connected.
3. Open a company there and press **Open with the plugin**.
4. The form opens empty, and the plugin's button shows a **!**. Press it. The button then shows how many fields were filled in. Check them, do the rest and send the form.
5. Press the button again and then **I sent it**.

### Filling in as the form opens

Off at first. Press the plugin's button on an Outis page and then **Turn on**. Firefox asks you to allow access to all websites, because the forms are on hundreds of them; what the plugin does with it is in [docs/security.md](../docs/security.md#the-firefox-plugin). The button in Outis is then called **Open and fill**. A form that takes longer than about 8 seconds to appear, comes after another page with fields, or is at an address Outis didn't expect still waits for a press, and the button shows a **!**. **Turn off** in the same place gives the access back.

## Without a real company

Run `outis mcp --demo`. It prints the command that opens an Outis with made-up data, whose forms are on your own computer.

## Files

| File | Does |
|---|---|
| `fields.js` | Recognizes the fields of a form and fills them in. Runs in the company's page after you press the button |
| `places.js` | Decides whether a page is the form Outis expects, and names the access to ask Firefox for |
| `background.js` | Keeps which Outis is connected and which tab belongs to which form, marks the toolbar button, and fills in by itself when that is on |
| `outis-page.js` | Runs on Outis: hides the note on the Forms page, shows and names the button for the plugin, hands the details over, and sends the sheet's own **I sent it** |
| `panel.html`, `panel.css`, `panel.js` | The panel under the toolbar button |

Plain JavaScript without a build step: what Mozilla signs is what is here. `go test ./internal/browser -run 'TestPlugin|TestPanel'` runs it in Chrome against made-up forms, with `OUTIS_TEST_CHROME` naming the Chrome to use. Firefox itself is tried by hand.

`scripts/extension.sh dist` packs it. How to sign and release it is in [docs/outis-release.md](../docs/outis-release.md#the-firefox-plugin).
