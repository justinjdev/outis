// Adapted from auto-identity-remove (MIT). See THIRD_PARTY_NOTICES.md.

export type FieldRole =
  | 'firstName' | 'lastName' | 'fullName' | 'email' | 'city' | 'state' | 'zip'
  | 'phoneNational' | 'phoneE164' | 'consent' | 'relationship';

interface BrokerBase {
  name: string;
  url: string;
}

export interface FormBroker extends BrokerBase {
  kind: 'form';
  fields: Record<string, FieldRole>;
  submit: string;
}

export interface ManualBroker extends BrokerBase {
  kind: 'manual';
}

export type Broker = FormBroker | ManualBroker;

const NOT_A_FULL_NAME = [
  'first', 'last', 'fname', 'lname', 'surname', 'family', 'given', 'middle',
  'user', 'nick', 'company', 'business', 'organi', 'file', 'maiden',
];

const fullNameInput = (attr: 'name' | 'placeholder'): string =>
  `input[${attr}*="name" i]${NOT_A_FULL_NAME.map((w) => `:not([${attr}*="${w}" i])`).join('')}`;

const FIRST = 'input[name*="first" i]';
const LAST = 'input[name*="last" i]';
const EMAIL = 'input[type="email"]';
const STATE = 'input[name*="state" i]';
const ZIP = 'input[name*="zip" i]';
const SUBMIT = 'button[type="submit"]';
const ANY_SUBMIT = 'button[type="submit"],input[type="submit"]';

const form = (name: string, url: string, fields: Record<string, FieldRole>, submit: string): FormBroker =>
  ({ kind: 'form', name, url, fields, submit });

const manual = (name: string, url: string): ManualBroker => ({ kind: 'manual', name, url });

const subjectForm = {
  '#subject-firstname': 'firstName',
  '#subject-lastname': 'lastName',
  '#subject-email': 'email',
  '#agreement': 'consent',
} as const;

export const brokers: readonly Broker[] = [
  form('Spokeo', 'https://www.spokeo.com/optout', { 'input[name="email"]': 'email' }, ANY_SUBMIT),
  form('WhitePages', 'https://www.whitepages.com/suppression-requests',
    { 'input[name="name"]': 'fullName', 'input[name="email"]': 'email' }, SUBMIT),
  form('FastPeopleSearch', 'https://www.fastpeoplesearch.com/optout', {
    '#optout-start select[name="am"]': 'relationship',
    '#firstname': 'firstName',
    '#lastname': 'lastName',
    '#optout-start #email': 'email',
    '#optout-start input[name="legal"]': 'consent',
  }, '#optout-start button[type="submit"]'),
  form('TruePeopleSearch', 'https://www.truepeoplesearch.com/removal',
    { [`${fullNameInput('name')},${fullNameInput('placeholder')}`]: 'fullName', [EMAIL]: 'email' }, SUBMIT),
  form('BeenVerified', 'https://www.beenverified.com/app/optout/search', {
    'input[name="firstName"]': 'firstName', 'input[name="lastName"]': 'lastName', 'select[name="state"]': 'state',
  }, SUBMIT),
  form('Intelius', 'https://www.intelius.com/optout', {
    'input[name="firstName"]': 'firstName', 'input[name="lastName"]': 'lastName', [EMAIL]: 'email', 'select[name="state"]': 'state',
  }, SUBMIT),
  form('PeopleFinders', 'https://www.peoplefinders.com/opt-out',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [EMAIL]: 'email', [STATE]: 'state' }, ANY_SUBMIT),
  manual('PeopleSmart', 'https://www.peoplesmart.com/svc/optout/search/contact_optouts'),
  form('MyLife', 'https://www.mylife.com/privacy-policy/', { [EMAIL]: 'email' }, SUBMIT),
  form('Nuwber', 'https://nuwber.com/removal/link', { [EMAIL]: 'email' }, SUBMIT),
  form('FamilyTreeNow', 'https://www.familytreenow.com/optout',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [EMAIL]: 'email' }, SUBMIT),
  form('CheckPeople', 'https://checkpeople.com/opt-out', { '#requestorEmail': 'email' },
    'button[type="submit"]:has-text("Continue")'),
  form('ThatsThem', 'https://thatsthem.com/optout',
    { [fullNameInput('name')]: 'fullName', 'input[name*="email" i]': 'email' }, SUBMIT),
  form('USPhonebook', 'https://www.usphonebook.com/removal', subjectForm, '#BRP'),
  form('SmartBackgroundChecks', 'https://www.smartbackgroundchecks.com/remove', {
    '#subject_fn': 'firstName', '#subject_ln': 'lastName', '#subject_email': 'email', '#confirm_authorize': 'consent',
  }, 'form:has(#subject_fn) button[type="submit"]'),
  form('SearchPeopleFree', 'https://www.searchpeoplefree.com/opt-out',
    { [fullNameInput('name')]: 'fullName', 'input[name*="email" i]': 'email' }, SUBMIT),
  form('PeopleSearchNow', 'https://www.peoplesearchnow.com/opt-out', subjectForm, '#BRP'),
  form('SocialCatfish', 'https://socialcatfish.com/opt-out/?id=request_optout',
    { '#first-name': 'firstName', '#last-name': 'lastName', '#email': 'email', '#ccpa_state': 'state' },
    'button[type="submit"]:has-text("Submit Now")'),
  form('NationalPublicData', 'https://nationalpublicdata.com/optout.html',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [EMAIL]: 'email' }, SUBMIT),
  form('PrivateRecords', 'https://www.privaterecords.net/api/helper/optOutLight/search?type=removal', {
    '#first': 'firstName', '#last': 'lastName', '#city': 'city', '#zip': 'zip', '#state': 'state', '#contact-email': 'email',
  }, '#submit-btn'),
  manual('Acxiom', 'https://www.acxiom.com/optout/'),
  manual('LexisNexis', 'https://consumer.risk.lexisnexis.com/optrequest'),
  manual('ZoomInfo', 'https://privacyrequest.zoominfo.com/remove/verify'),
  manual('Clearbit', 'https://preferences.clearbit.com'),
  manual('Andrews Wharton', 'https://www.andrewswharton.com/'),
  form('Addresses.com', 'https://www.addresses.com/optout.php',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [EMAIL]: 'email' }, ANY_SUBMIT),
  form('AnyWho', 'https://www.anywho.com/optout',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [EMAIL]: 'email' }, ANY_SUBMIT),
  form('TruthFinder', 'https://www.truthfinder.com/opt-out/',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [STATE]: 'state' }, SUBMIT),
  form('InstantCheckmate', 'https://www.instantcheckmate.com/opt-out/',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [STATE]: 'state' }, SUBMIT),
  manual('Epsilon', 'https://legal.epsilon.com/dsr/'),
  form('Equifax (marketing)', 'https://myprivacy.equifax.com/opt-in-opt-out/personal-info/',
    { [FIRST]: 'firstName', [LAST]: 'lastName', [EMAIL]: 'email', [ZIP]: 'zip' }, ANY_SUBMIT),
  form('Experian (marketing)', 'https://www.experian.com/privacy/opting_out.html',
    { [FIRST]: 'firstName', [LAST]: 'lastName', 'input[name*="city" i]': 'city', [ZIP]: 'zip' }, ANY_SUBMIT),
  manual('DataAxle', 'https://www.data-axle.com/privacy-rights-request/'),
  manual('Truecaller', 'https://www.truecaller.com/unlisting'),
  form('Sync.ME', 'https://sync.me/unsubscribe/',
    { '#name': 'fullName', '#email': 'email', '#phoneNumber': 'phoneNational' }, 'button[type="submit"]:has-text("Send")'),
  form('CallApp', 'https://callapp.com/how-to/unlist-phone-number',
    { 'input[name="phone"]': 'phoneE164', 'input[name="email"]': 'email' }, 'button[type="submit"]:has-text("Send")'),
  form('NumLookup', 'https://www.numlookup.com/opt_out',
    { 'input[name="optout_number"]': 'phoneNational' }, 'input[type="submit"]'),
  manual('National Do Not Call Registry', 'https://www.donotcall.gov/register.html'),
  manual('Spy Dialer', 'https://www.spydialer.com/consumers/wizards.aspx'),
  manual('Google - Results About You', 'https://myaccount.google.com/data-and-privacy'),
  manual('Google - Outdated Content', 'https://search.google.com/search-console/remove-outdated-content'),
  manual('CalPrivacy DROP', 'https://consumer.drop.privacy.ca.gov'),
];
