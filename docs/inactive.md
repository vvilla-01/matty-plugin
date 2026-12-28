[The Matty Plugin manual](README.md)

# Inactive accounts

An account that nobody has used for a number of days, 30 unless you change it, has its password erased,
is signed out everywhere and is deactivated.

**It is off by default**, and nobody is deactivated in the first 24 hours after you switch it on. Use
them to read [Who goes next](#who-goes-next) and to put people on the **Never deactivate** list.

## What happens to an account

1. **Its password is erased.** Nobody can sign in to an account without a password, so an old password
   that leaked is of no use, also after the account is activated again. Mattermost lets no plugin
   *set* a password, so the plugin cannot give the account a random one. An erased password does the
   same job as a random one that nobody knows.
2. **It is deactivated**, as in **System Console > Users**, which signs it out on every device.

Its messages, its channels and what the plugin keeps of it stay. Mattermost sends its owner nothing
about it.

An account that signs in through GitLab, LDAP, SAML or the like has no password in Mattermost: it only
is deactivated. If your sign-in service decides which accounts are active, it may activate it again.

## Letting somebody back in

Activate the account in **System Console > Users**. Its owner then chooses a new password with **Forgot
your password?** on the sign-in page, which needs a mail server set up in Mattermost, or you set one for
them there. Activating it counts as using it, so they have the full number of days to come back.

Personal access tokens of the account do not work while it is deactivated, and work again when it is
activated. Take them away in **System Console > Users** if they should not.

## What counts as using an account

The newest of these, whichever app it came from:

- signing in, and any request made while signed in: the web, the desktop, a phone, Matty;
- being connected, as Mattermost's own status or this plugin saw it;
- writing a message;
- being created, activated, or changed in any other way, by its owner or by an admin.

Time in which the server or the plugin did not run for more than two hours does not count against
anybody. While this is on, the plugin notes when people were last connected, as for
[Last online](security.md#last-online), and shows it to nobody unless **Show when people were last on**
is on too.

## Who is never deactivated

- **System admins**, so that nobody can be locked out of their own server.
- **Bots**, and people from other servers in shared channels.
- **Everybody on the Never deactivate list.** Put the owners of bots there: when a person is
  deactivated, Mattermost switches their bots off too, unless **Disable bot accounts when owner is
  deactivated** is off in **System Console > Integrations > Bot Accounts**.

Guests are deactivated like everybody else.

## The settings

In **System Console > Plugins > Matty**, section **Inactive accounts**:

| Setting | Default | What it does |
|---|---|---|
| Deactivate inactive accounts | off | Switches it on. Switching it off and on again starts the first 24 hours again. |
| After this many days without activity | 30 | From 1 to 6 is taken as 7; blank or 0 is the default, 30. Lowering it starts the first 24 hours again. |
| Never deactivate | *(empty)* | Usernames, one a line. Lines starting with `#` are ignored. |
| Who goes next | | The card: see below. |

It needs Mattermost on **PostgreSQL**. On any other database nobody is deactivated, and the card says so.

## Who goes next

The card goes by the settings as saved, also while the feature is switched off. It shows:

- the accounts that go first, when each was last used, and when it goes if it is not used before then;
- how many accounts are left alone, and names on the list that no active account has;
- the accounts that went last, and any that could not be deactivated, with the reason.

It changes nothing by itself.

## When it runs

- It looks every half hour, on one server of a cluster, and deactivates at most 200 accounts each time.
- Right before each account it reads again when that account was last used, so somebody who has just
  come back is left alone.
- An account that could not be deactivated is tried again a day later.
- Somebody taken off the list, whose days are already over, goes at the next look.

After each look that deactivated somebody, the plugin's bot sends every system admin a direct message
with the names. The last 500 are kept in the plugin's store. Each one is also in the server log
("Deactivated an inactive account") and, where that is set up, in Mattermost's audit log as
`mattyDeactivateInactive`.

## The route

`GET /plugins/ceo.villa.matty/api/v1/admin/inactive` is what the card reads: for system admins only, and
only with `X-Requested-With: XMLHttpRequest` (403 without either). See the
[contract](../contract/README.md#inactive-accounts).

## How it reads the database

The plugin API cannot say when an account was last used on every device, so the plugin reads Mattermost's
own tables through Mattermost's own connection to the database: on the main database server, in
read-only transactions, with every value passed as a parameter. It reads columns of Users, Bots, Status,
Sessions and Posts, never a password, a session's token or the text of a message, and it writes nothing
with SQL. The erasing and the deactivating go through the plugin API, so Mattermost does its own tidying,
caches and events.
