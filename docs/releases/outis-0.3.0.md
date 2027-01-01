**Use Outis from Claude.** If you'd rather ask than click, connect Claude to your Outis: "What needs me?", "Show me the letters", "Answer this company". The web pages work as before, on the same data, and you can switch at any time.

- Settings has a new card, "Use Outis from Claude", with the line to paste for Claude Code. There is also a file for the Claude desktop app: `outis_SYSTEM_PROCESSOR.mcpb` below.
- Outis must be running. Claude only connects to it.
- Nothing is sent, saved about you or set to send more without your yes, in a box in the chat or on the Automation page.
- **What Claude reads goes to Anthropic** under your own Claude account: your profile, the letters and the companies' replies.
- On Proxmox you can let Claude in with a key that can do nothing but this: [how](https://github.com/justinjdev/outis/blob/outis-v0.3.0/docs/mcp.md#outis-in-a-proxmox-container). It is off until you turn it on.

This part is experimental. It was tried with Claude Code and made-up data. The file for the desktop app and the connection on Windows have not been tried on a real computer yet.

**Letters for more states.** If you live in one of the 23 US states with a general privacy law, your letters now cite it. Legal references in seven other letters are corrected.

**Replies.** You can answer any company's reply from the Replies page, with or without the AI.

**Safer sending**

- No company is written to twice after a crash, or while a send is stopping.
- A company that answers while letters are going out is left out.
- A reply from a sender nobody could confirm changes nothing without you.

**What is gone**

- Signing in with Microsoft. Outlook.com, Hotmail and Live addresses can't send from Outis any more, so use another mail account.
- Most commands. The web app does that work. What stays is in [the list of commands](https://github.com/justinjdev/outis/blob/outis-v0.3.0/docs/commands.md).

To update on Proxmox, paste the install line again. Your data stays.
