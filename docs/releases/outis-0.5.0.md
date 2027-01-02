**A Firefox plugin can fill in the web forms.** More than 200 companies take no email, only their own form. The new plugin types your details into it. You check the form, do the CAPTCHA, send it and press **I sent it**.

- Get it from the **Forms** page, which also says how to connect it. It needs Firefox 140 or later on a computer.
- It can also fill in a form as soon as it opens. That is off until you turn it on, because Firefox then has to give it access to all websites.
- **It is experimental.** So far it has only been tried on made-up forms, not on a real company's.
- While it is installed, Firefox asks GitHub now and then for a newer version of it. GitHub sees your IP address.

**On Proxmox, Outis answers at `https://outis.local`** on your home network, so you no longer need its number. The address with the number keeps working.

**Fixed**

- A form you filled in, or a confirmation link you opened, no longer counts as a confirmed deletion. Outis now says that the company still has to answer. Requests already marked as confirmed stay as they are.
- The evidence report names your own state's authority in all 23 states whose law the letters use. Before, it knew only Colorado's.
- When Claude fills in a form you approved, it can no longer end up on another company's form at the same form service.
- Switching person on a company's page no longer ends on "not found".

**Companies**

- 8 were added from the Texas registry, and 5 have a corrected request page.
- If you save your phone's advertising ID in your profile, the Forms page also lists the companies that know only that ID.

The file for the Claude desktop app (`.mcpb`) has still not been tried in the real app.

To update on Proxmox, paste the install line again. Your data stays.
