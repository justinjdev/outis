# What the 28 opt-out forms really need

Read-only checks on 2026-12-31 from a home connection in Texas. Nothing was typed, clicked or submitted, apart from the user trying the human checks by hand.

"Every expected field is visible" turned out to be too weak a test. The inherited definitions left out required fields and later steps.

## Can plausibly run unattended (6, no submission tested)

| Site | Needs | Notes |
|---|---|---|
| ThatsThem | name, street, city, state, zip, email, phone | Definition listed only name and email |
| PrivateRecords | name, date of birth, city, zip, state, email | One confirmation click by email |
| CallApp | phone, email | Confirmation email starts the process |
| Sync.ME | name, email, phone | Cookie notice covers the form. The inherited notes say a Turnstile check passes by itself, but not headless |
| CheckPeople | email, consent | Emailed link leads to further steps, not seen yet |
| PeopleConnect (TruthFinder, InstantCheckmate, probably Intelius) | email, consent | Emailed link leads to further steps, not seen yet |

## Better by email

- Spokeo (and AnyWho, which redirects to it): the form requires the URL of your listing. The inherited list also has privacy@spokeo.com.
- BeenVerified, PeopleFinders, Nuwber, NumLookup, MyLife: Delistd lists an address. MyLife's has bounced.

## Not suitable for unattended use

| Site | Why |
|---|---|
| SocialCatfish | CAPTCHA on the form |
| WhitePages | Needs your listing URL, five steps, and a phone call according to BADBOOL |
| Equifax (marketing) | Shows SSN and date of birth fields. Not a people-search listing |
| Experian (marketing) | A page of links to separate opt-outs, no form |
| TruePeopleSearch, FastPeopleSearch, USPhonebook, FamilyTreeNow, SearchPeopleFree, SmartBackgroundChecks, PeopleSearchNow, NationalPublicData | Human check in front of the page. No email route found |
| Addresses.com | Page is gone (404) |

Human check test: TruePeopleSearch and FastPeopleSearch timed out with the user at the keyboard. BeenVerified was not finished. Installed Chrome, visible and headless, met the same checks.

## Update: DuckDuckGo's playbooks

Source: `pir/pir-impl/src/main/assets/brokers` in duckduckgo/Android at ff6560d (Apache-2.0). 101 playbooks, 42 active. Read only, not run.

- **PeopleFinders is the parent opt-out for six of the eight uncovered sites:** TruePeopleSearch, FastPeopleSearch, USPhonebook, SearchPeopleFree, SmartBackgroundChecks and PeopleSearchNow. Also for advancedbackgroundchecks, cyberbackgroundchecks, fastbackgroundcheck and usa-people-search. This is DuckDuckGo's modelling, not a statement by PeopleFinders.
- The PeopleFinders form shows our browser a human check. Delistd lists customercare@peoplefinders.com, taken from the California and Oregon broker registries. Whether an emailed request also clears the six sites is unknown.
- **Whitepages has a second route:** a Zendesk request form with no CAPTCHA step in the playbook and a Texas option. It is also the parent for 411.com and peoplesearch.com. This replaces the "not suitable" entry above, subject to a check in our browser.
- Five other active playbooks have their own form and no CAPTCHA step: americaphonebook, floridaparcels, menstoppingviolence, nictusa, unitedstatesphonebook. All five need the person's listing found first. Not opened by us. InfoTracer and KidsLiveSafe were listed here at first, but both have a Turnstile check.
- NationalPublicData needs the listing URL and a Turnstile token. FamilyTreeNow has no playbook. Both stay uncovered.
- Steps that call DuckDuckGo's CAPTCHA solving are not reused.
- Intelius: Delistd lists privacy@intelius.com as well as the PeopleConnect form.

## Live check of the 411.com form, 2026-12-31

Read-only: nothing typed, nothing sent, home connection. Headless Chrome with its own user agent got a Cloudflare check in place of the form. Chrome in a visible window had received the form, without a CAPTCHA, earlier the same day. So "no CAPTCHA step in the playbook" does not mean the form opens unattended.

Email route: the Whitepages Consumer Privacy Rights page (last updated 2026-12-02, read 2026-12-31) names privacyrequest@whitepages.com for opt-out and deletion in its California section and says to allow two business days for a reply. Its section for Texas and other states instead points to the FAQ for removing a listing and to support@whitepages.com for other requests and appeals.

## Who runs which site, 2026-12-31

From the California data broker registry (https://cppa.ca.gov/data_broker_registry/registry.csv). **This replaces the PeopleFinders parent claim above:** PeopleFinders files only peoplefinders.com, findaneighborhood.com and studordud.com. DuckDuckGo's grouping is not ownership.

| Letter to | Sites it names | Email in the filing |
|---|---|---|
| Mississippi Tornado Alley, LLC | FastPeopleSearch, USPhoneBook, SearchPeopleFree, SmartBackgroundChecks, CyberBackgroundChecks, FastBackgroundCheck, AdvancedBackgroundChecks, PeopleSearchNow, USA-People-Search, Phonebooks.com | support@fastpeoplesearch.com |
| Free Data Services, LLC | TruePeopleSearch | support@truepeoplesearch.com |
| Family Tree Now, LLC | FamilyTreeNow | privacy@familytreenow.com |

The first two report no deletion requests at all, only opt-outs, and SearchPeopleFree answered an email on 2026-08-20 by pointing to its form. So these letters may be refused or redirected.

Leads came from Incogni's guides (https://blog.incogni.com/opt-out-guides/). They also say Radaris is offline and list a backup email for Spokeo; neither was checked.
