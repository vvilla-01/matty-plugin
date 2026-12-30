[The Matty Plugin manual](README.md)

# Inactive accounts

An account that nobody uses is closed in two steps:

1. After **30 days** without use, its password is reset and it is signed out everywhere. The account stays
   active.
2. After **60 days** without use, it is deactivated.

You can change both numbers. Both count from the day the account was last used, so with these numbers the
second step comes 30 days after the first.

**The owner is warned 7 days before each step**, in a direct message from the plugin's bot. See
[The warning](#the-warning), also for when Mattermost sends an email about it.

**It is off by default**, and nothing is done in the first 24 hours after you switch it on. Use them to read
[Who is next](#who-is-next) and to put people on the list **Leave these accounts alone**.

## What happens to an account

1. **Its password is reset**: the old one is erased. Nobody can sign in to an account without a password,
   so an old password that leaked is of no use, also after the account is activated again. Mattermost lets
   no plugin *set* a password, so the plugin cannot give the account a random one. An erased password does
   the same job as a random one that nobody knows. Every device is signed out. A bearer token
   [made here](unlocking.md#set-up-streaming) for the account is replaced as well, so the old one can't start a
   stream any more; its owner sees the new one once they are back.
2. **It is deactivated**, as in **System Console > Users**.

Its messages, its channels and what the plugin keeps of it stay. The warning before each step is all its
owner gets: neither Mattermost nor the plugin tells them when it is done.

An account that has gone unused for more than the second number of days when you switch this on has both
done at once, 7 days after its owner was warned.

An account that signs in through GitLab, SAML or the like has no password in Mattermost: it only is
deactivated. If your sign-in service decides which accounts are active, it may activate it again.

## The warning

Seven days before the password is reset, the plugin's bot sends the account's owner a direct message: on which
day that happens, that opening the chat before then is enough to keep the account as it is, and when the
account is deactivated otherwise. Seven days before the deactivation it sends another, which says how to
choose a new password in time. An account without a password here gets only the second. When the two steps
lie so close together that both warnings would go out before the first step, they are one message.

**Nobody is locked out before the day their warning named.** So an account that is overdue when you switch this
on has its seven days from the warning, which goes out after the first 24 hours. The owner is warned again
when a higher number of days makes the step come more than a day later than the warning said. They are also
when the server was away for more than a day and was not back by the day that was named, but only once. After an
outage that long, nobody who was warned before it is locked out in the first 12 hours.

**Whoever opens the chat has come back**, so somebody who stays away learns of the message only outside of it:

- **By email.** Mattermost sends an email about a direct message from the bot as about any other, with its text
  in it. That needs **Enable Email Notifications** on in **System Console > Site Configuration >
  Notifications** and a mail server set up in **Environment > SMTP**. The card says so when the first is off or
  the second has not been filled in; whether the mail server takes the emails, it cannot say. Where **Email
  Notification Contents** is set to generic, on a server with a licence, the email only says that the bot wrote.
  Nobody gets one who has switched off email notifications in their own settings, has muted the bot's messages,
  or was set to **Do Not Disturb** or **Out of Office** when they left. Nor does anybody whose address is not
  verified, on a server that requires that.
- **On a phone** that is still signed in, as a notification like any other, from Mattermost's own app or
  [from Matty](push.md).

A phone's app may fetch the message by itself when its notification comes in. Mattermost can take that for
activity of the owner, and then the account's days start again.

A message that cannot be sent is tried again every day, with the same day in it, and holds nothing up. The
system admins are not told of the warnings. The card shows who had theirs, up to 200 of them, and the server log
has a line for each ("Warned the owner of an inactive account").

## Coming back

**After the first step**, the owner chooses a new password with **Forgot your password?** on the sign-in
page, which needs a mail server set up in Mattermost. Or you set one for them in **System Console > Users**.
A new password counts as using the account, so all of the days start again.

**After the second step**, activate the account in **System Console > Users** first. Then the owner needs a
new password, in the same way. Activating it counts as using it, so they have the full number of days to
come back.

Mattermost refuses to activate an account while the server has as many active ones as it allows: 250
without a licence, or what the licence says. A server that has more than that now cannot let anybody
back in until it has fewer.

## What counts as using an account

The newest of these, whichever app it came from:

- signing in, and connecting: opening the app in the web, on the desktop or on a phone, or Matty;
- opening a channel, and writing a message;
- being connected or online, as this plugin or Mattermost's own status saw it;
- being created, activated, or changed in any other way, by its owner or by an admin. The plugin's own
  [live badge](unlocking.md#how-a-person-gets-a-red-dot) is such a change too, so somebody who still goes
  live counts as here.

While this is on, time in which the server or the plugin did not run for more than two hours does not
count against anybody. Time from before you switched it on does: after an outage of weeks, wait a few
days before switching it on. While this is on, the plugin notes when people were last connected, as for
[Last online](security.md#last-online), and shows it to nobody unless **Show when people were last on**
is on too.

## Who is left alone

These keep their password and are never deactivated:

- **System admins**, so that nobody can be locked out of their own server.
- **Bots**, and people from other servers in shared channels.
- **Accounts a program may be using**: those with a personal access token that still works, or with an
  app connected to them (OAuth 2.0). Mattermost does not keep when most requests of a program were
  made, so nobody can tell whether such an account is in use. The card names the ones that would be due
  otherwise. When the token or the app is taken away or runs out, the account is treated like any other,
  with the full number of days from then.
- **Accounts from LDAP**, because Mattermost lets no admin activate one again: the directory decides.
- **Everybody on the list Leave these accounts alone.** Put the owners of bots there: when a person is
  deactivated, Mattermost switches their bots off too, unless **Disable bot accounts when owner is
  deactivated** is off in **System Console > Integrations > Bot Accounts**. Somebody on the list whose
  username changes while this is on stays protected, and the card asks you to put the new name on the
  list.

Guests are treated like everybody else.

## The settings

In **System Console > Plugins > Matty**, section **Inactive accounts**:

| Setting | Default | What it does |
|---|---|---|
| Deactivate inactive accounts | off | Switches it on. Switching it off and on again starts the first 24 hours again. |
| Reset the password after this many days | 30 | Days without use. From 1 to 6 is taken as 7; blank or 0 is the default, 30. Lowering it starts the first 24 hours again. |
| Deactivate after this many days | 60 | Days without use, counted from the last use too. From 1 to 6 is taken as 7; blank or 0 is the default, 60. An account is never deactivated before its password is reset: with fewer days here than above, both are done together after the days above. Lowering it starts the first 24 hours again. |
| Warn the owner first | on | Whether the bot sends [the warning](#the-warning). Switching it off starts the first 24 hours again. The days that warnings have named already are kept. |
| Days of warning | 7 | How many days before each step. Never more than half of the days until the reset, so with 7 days until then it is 3. Blank or 0 is the default, 7. |
| Leave these accounts alone | *(empty)* | Usernames, one a line. Lines starting with `#` are ignored. Taking somebody off the list starts the first 24 hours again. |
| Who is next | | The card: see below. |

It needs Mattermost on **PostgreSQL**. On any other database nothing is done, and the card says so.

Matty Plugin 4.12.0 had one number of days, after which it did both. After an update from it, that number is
when the password is reset, and accounts are deactivated after 60 days, or after that number if it is more
than 60. An account that Mattermost refuses to deactivate kept its password in 4.12.0, and loses it now. 4.12.0
warned nobody. After an update from it the warnings are on, and the accounts that were about to go have
their days from the warning.

**Before going back to 4.12.0, switch this off and save.** Otherwise 4.12.0 deactivates, within half an hour,
everybody who is past the days for the reset, also people whose warning named a later day.

## Who is next

The card goes by the settings as saved, also while the feature is switched off. It shows:

- the accounts that come first, when each was last used, when its owner was or is warned, and when its
  password is reset and when it is deactivated if it is not used before then;
- how many accounts are left alone, the ones a program may be using, and names on the list that no
  active account has;
- the last ten accounts that were deactivated, the last ten whose password was reset, and every one for
  which that did not work and still is to be done, with the reason.

It changes nothing by itself.

## When it runs

- It looks every half hour, on one server of a cluster, and warns of, resets or deactivates at most 200
  accounts each time.
- Right before each account it reads again when that account was last used, so somebody who has just
  come back is left alone.
- The first 24 hours are hours in which the server ran: an outage in them makes them longer.
- What did not work is tried again every day. An account whose password could not be erased is not
  deactivated either. One that Mattermost refuses to deactivate, because of something in its profile, stays
  active without a password.

After each look that reset or deactivated something, the plugin's bot sends every system admin a direct
message with the names. An account for which it did not work is named once, until somebody has used it
again. With [notices to ntfy](ntfy.md) on, how many it was goes there too, with no names. The last 500 are
kept in the plugin's store. Each one is also in the server log ("Erased the password of an inactive account",
"Deactivated an inactive account") and, where that is set up, in Mattermost's audit log as
`mattyResetInactivePassword` or `mattyDeactivateInactive`.

## The route

`GET /plugins/ceo.villa.matty/api/v1/admin/inactive` is what the card reads: for system admins only, and
only with `X-Requested-With: XMLHttpRequest` (403 without either). See the
[contract](../contract/README.md#inactive-accounts).

## How it reads the database

The plugin API cannot say when an account was last used on every device, so the plugin reads Mattermost's
own tables through Mattermost's own connection to the database: on the main database server, with
single SELECT statements and every value passed as a parameter. It reads columns of Users, Bots, Status,
Sessions, UserAccessTokens, OAuthAccessData, ChannelMembers and Posts, never a token or the text of a
message, and of a password only whether there is one. It writes nothing with SQL. The erasing and the
deactivating go through the plugin API, so Mattermost does its own tidying, caches and events.
