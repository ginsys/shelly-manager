# Shelly Manager UI Guide - Export/Import System

## Overview

The Shelly Manager UI provides a comprehensive, user-friendly interface for managing the export/import system. Built with Vue.js 3, TypeScript, and modern web technologies, the interface offers powerful features while maintaining accessibility and responsiveness across all devices.

## Table of Contents

- [Key Features](#key-features)
- [Navigation and Layout](#navigation-and-layout)
- [Backups](#backups)
- [Metrics Dashboard](#metrics-dashboard)
- [Notification System](#notification-system)
- [Accessibility Features](#accessibility-features)
- [Troubleshooting](#troubleshooting)

## Key Features

### 🎯 Core UI Components

#### Backups Page
- **One page**: Backups and the devices file are both on [Backups](#backups)

#### Schema-Driven Forms
- **Dynamic Forms**: Forms generated from backend schemas
- **Real-time Validation**: Instant feedback on input validation
- **Preview Capabilities**: See results before execution
- **Smart Defaults**: Intelligent default values based on context

#### File Management
- **Upload**: A backup file from your computer goes into the list of backups
- **Progress Tracking**: Visual progress indicators for large operations
- **Download Management**: Secure file downloads with expiration
- **File Validation**: The server checks an uploaded file before it stores it

### 🛠️ Advanced Features

#### Metrics Integration
- **WebSocket Connection**: Real-time metrics via WebSocket
- **Dashboard Widgets**: Configurable dashboard widgets
- **Alert System**: Visual alerts and notifications
- **Performance Monitoring**: System performance visualization

## Navigation and Layout

### Main Navigation

Every page is reached from the top bar, or from a page the top bar reaches. A menu opens on a
click, or on Enter or Space on its button; Tab moves into its items. It closes on Escape (focus
returns to its button), on a click outside it, when focus leaves it, and when you choose an item.

```
Top bar:
├── Devices                      /
│   └── a device                 /devices/:id (from the list), with its configuration and history
├── Templates                    /templates
│   └── a template               /templates/:id (from the list)
├── Drift                        /devices/differences (Settings that differ)
│   ├── Past checks              /drift/reports (a button of that page)
│   └── Trends                   /drift/trends (a button of that page)
├── New devices                  /provisioning
│   └── Earlier set-ups          /provisioning/tasks (a button of that page)
│       └── a set-up             /provisioning/tasks/:id (View, from the list)
├── Backups                      /export/backup
├── Notifications ▼
│   ├── Channels                 /notifications/channels
│   │   └── a channel            /notifications/channels/:id (Edit, from the list)
│   ├── Rules                    /notifications/rules
│   └── History                  /notifications/history
├── Metrics                      /dashboard
└── Admin                        /admin, with the card Wi-Fi agents (/admin#wifi-agents)
```

The menus are listed in `ui/src/layouts/MainLayout.vue` and drawn by `ui/src/components/NavMenu.vue`.
A new page needs an entry there, or a link from a page that has one.

#### The device list

The Devices page (`/`) lists every device. Search and the sortable column headers work on all of them, not only on
the page shown; **Columns** picks what the table shows. Search looks in the name, the host name, the description, the
IP address, the MAC address and the type. The **Host name** column stands between the name and the address.

Where the server has a [router](router.md#what-a-device-shows), a mark `✓` at the address or the host name says that
the router reserves or holds the same. Where it holds another one, a second line in the cell says which: **Reserved:**
at the address, **On the router:** at the host name. A server without a router shows both columns without marks.

The **Saved settings** column says whether the settings saved in Shelly Manager were sent, and what the last reading of
the device showed:

- **Not sent yet**: no send of the saved settings is confirmed. A save of a template or of the device's own settings
  does this only where the device's merged settings change.
- **Drifted, 2 settings, checked 10 minutes ago**: the last reading differed from the saved settings. The words lead to
  the device's **Settings** tab, which shows where.
- **Sent to device, not checked since**: the last send was confirmed, and no reading made after it is stored.
- **Sent to device, last checked 3 days ago**: the last reading agreed, but it is more than 24 hours old.
- **Sent to device, not checked**: the last reading could not be compared. The text that shows when you point at the
  words says why.
- **In sync, checked 10 minutes ago**: a reading of the last 24 hours agreed with the saved settings.
- **None**: Shelly Manager has no saved settings for the device.

A check is a reading that Shelly Manager stored: **Check all devices**, **Check now**, a search or a read on the page of
one device makes one. Only a reading that began after the last send counts. The list itself reads no device, so a change
made on a device shows only after the next reading. Passwords, actions, switched-off values and the settings that a send
leaves out are not compared.

Above the table, a line says how many devices are **not sent yet**, how many are **drifted** and how many **could not be
checked**, each with **Show only these**, or **Show only this one** where it is one. One device can be in two of these
counts. The button clears the search box, so the list holds every device that the line counts. In that view the words in
the **Saved settings** column lead to the device's **Settings** tab, where **Send to device** is. **Show all devices**
goes back and clears the search box.
The page reads the list when you open it or return to it, and on **Refresh**.

Where a device is drifted or not sent, that line also links **Show which settings differ**. The page it opens,
**Settings that differ** (`/devices/differences`), is also what **Drift** in the top bar opens. Its buttons **Past
checks** and **Trends** open the other drift pages, and each of those links back. A line says when the server
checks the devices automatically and when it last did, with a link to the [Admin page](#admin-page-scheduled-check). The page lists the drifted devices and then those not sent yet, each with
what is set here and what its last reading holds, for the settings that differ. A device that waits for a send and
cannot be compared says why, with the age of its stored reading where there is one. A reading from before the last send
is marked as that. Opening the page reads no device.

To send from this page, tick devices, or **Tick all** for one of the two groups, and press **Send to device**. One
confirmation names the devices. It also names those where a listed line changes how the device joins the network, and
those where nothing could be compared. Each device gets what is saved for it at that moment and that it has, not only
the lines on the page, a saved Wi-Fi password included.

**Send saved settings**, under **Bulk Operations** on the Devices page, opens this page and sends nothing. The devices
you ticked there are ticked here where this page lists them; the others are named above the list. A reload of the page
ticks nothing.

The devices are sent to one after another, and each is read again after its send. A device that did not answer and
got nothing is not read, and neither is one whose send the server refuses for its request limit or the admin key. A box
above the list says what came of each. A device that is being read or sent to is left out. **Stop** lets the current device finish and starts no
other; leaving the page does the same, and the result then shows in the notice at the top. The run also ends where the
server refuses more requests or the admin key. When it ends, no device is ticked. Reloading the browser ends a run
without a summary.

#### Passwords to enter again

While no encryption key is set, one line above the device list says `Passwords are stored readable: no encryption
key is set.` Passwords then stand as text in the database.

A password can be lost: the encryption key it was stored with is gone, or a backup was restored without its
passwords. While one is missing, a notice **Passwords to enter again** stands above the device list. Each line
names the device, template or notification channel and what is missing, and opens the page where you type it: the
device page with its login form open, the **Settings** tab for the device's settings, the template, or the
channel. On a template or a channel, press **Edit** first. A line goes once you have saved a new value for
everything it names, or removed it. The first five lines show; **Show all** opens the rest.

On the **Settings** tab, the template and the channel, a lost value is an empty box that reads **Not saved here. Type
it again.** A box that holds JSON text keeps its text and reads the same below it: type the lost value into the text.
For a password you no longer want, a template offers **Remove this password**. A password that no device can take, such
as the station password under **Network Settings**, cannot be typed: its box reads **Not saved here.**, and **Remove**
takes it out of the template. A webhook channel offers **Remove these headers** and **Remove this secret**, while you
have typed nothing in their place. The subject of an e-mail channel, and the channel and user name of a Slack channel,
may stay empty: type in such a box and leave it empty, and it reads **Removed when you save.** In an e-mail channel the
recipients box shows the addresses that are still saved: leave it as it is to keep the list, or type the whole list
again. Before **Edit**, the template and the channel page print **Not saved here.** where they would show a lost
value.

Where the value of a template is lost, a setting that the template gives the device reads **Not saved here.** beside
the name of the template. Type it on the template page, or type it on the **Settings** tab to give the device its own.

A line with no box reads **Not saved here.**, and so does a closed group for the settings it names. Where the page has
no box for a lost value of the device itself, **Reset** beside the line or **Reset everything set on this device**,
then **Save**, removes the device's own value, and that ends the device's line when nothing else in it is missing. A lost
action address has no **Reset** on its own row: **Reset the list** of the actions, or **Reset everything set on this
device**, ends it. Where the template page has no box for a lost value, the template's line ends when the template is
deleted.

Lost values that are no password, such as a hidden address, are listed too. Not listed is what you cannot type
on a page, such as a template's variables.

#### What a scheduled check found

**Recent checks** on the **Past checks** page lists the checks of the [scheduled check](#admin-page-scheduled-check). A
completed one says what it found:
how many devices were in sync, drifted, could not be checked, have no saved settings or were left out because the check ended early.

**Show devices** opens a check that has drifted devices or devices that could not be checked. It lists, under the names
they had then, the settings that differed and why a device could not be checked. It shows that check, not how the devices
are now: **Settings that differ** does that. A device deleted since the check has no link.

A scheduled check stores what it reads from a device it checks, so the Devices page and **Settings that differ** count that
reading too.

#### Check all devices, or the ticked ones

**Check all devices** on the Devices page reads every device in the list once, five at a time. Where saved settings
were sent to a device, what it reads is compared with them. It changes nothing on a device. For a device recorded as
asking for a login, it uses the stored one, or else the one a search tries without a typed login (see
[Search for devices](#search-for-devices)), and it asks you for none. A device whose settings were read, or that asks
for a login, counts as seen; one that gives no answer is not marked offline.

The page shows how far the check is, and the list reloads when it ends. The line then says when the check finished, how
many of the devices it checked and how many it could not. Somebody who leaves the page and comes back sees the same. A
check and a search do not run at the same time, and the page says when one did not start for that reason.

To check some devices only, tick them and press **Check now** under **Bulk Operations**. It contacts those devices and
no other, in the same way, and starts at once. The page then says what the check of the ticked devices did, and under
it what the last check of all devices did. What the other devices showed stays as it was. Where none of the ticked
devices exists any more, the page says that nothing was checked.

A device that did not answer a check reads **no answer** in the **Status** column until a later reading of it.

The card **Add to Past checks** of the same window is another thing: it compares the ticked devices with their saved
settings, also with settings not sent yet, records each difference on the **Past checks** page and sends the drift
notification. A run whose time limit leaves a device unread answers in the window only and records nothing there.

**Check all devices**, **Check now** and a scheduled check also renew the lines of the **Past checks** page. A
difference that is still there gets the new time, a new one gets a line, and one that is gone is closed. A device that
did not answer, waits for a send or cannot be compared keeps its lines. The reading that these checks keep holds no
actions, so close the line of an action with **Resolve**. A line that you close with **Resolve** comes back as a new line
when a later check still finds the difference.

Where the check could not read a device, the **Saved settings** column says why, until a later reading of the device:

- **No answer**: the device did not answer.
- **Login needed**: the device asks for a login and none is stored. Search again: the search tries the password you
  enter, then the login of the base template, or the configured one where no base template holds a login.
- **Login refused**: the device refused the login Shelly Manager tried.
- **Saved login refused**: the device refused its stored login. Change it on the device's page.
- **Could not be read**: open the device and read its settings.

These words take the place of **In sync** and of the **Sent to device** words. A device that is **Drifted**, **Not sent
yet** or **None** keeps that word, and the reason follows it, for example "Drifted, 2 settings, checked 3 days ago; no
answer 5 minutes ago".

#### Search for devices

**Search for devices** on the Devices page (`/`) opens a dialog that names the networks it searches. They come from
`discovery.networks` or from the [Admin page](#admin-page-search-for-devices-and-log).
A username (`admin` is filled in) and password are optional. On each found device that asks for a login and has none
stored, the search tries them first and then the login of the
[base template](#a-base-template-for-every-new-device), which the dialog names. The configured login
(`provisioning.auth_user` and `auth_password`, with `auth_enabled`) is tried only where no base template holds a
login. A template holds one when it switches the login on and gives a user and a password, also when it no longer
fits every device. The login a device accepts is saved for it. A stored login is never replaced, and a login goes only
to a device that shows the MAC address of its record. Until a search, a check or a read has saved a login, the page of
a device and a command to it still use the configured login.

A first-generation device receives a login unencrypted, also from **Check all devices** and **Check now**, so something on the device
network that imitates a locked Shelly could receive the base template's login. Where the base template cannot be read,
no search, check or read of a device starts.

The page shows the search while it runs, and the list reloads when it ends. The result says how many devices were
found and how many are new, for how many the settings were read, and each device for which they were not, with the
reason. A device that was found but could not be saved is listed with "could not be saved. See the server log."
For a device that still needs a login, search again with its password. One search runs at a time, and somebody who
leaves the page and comes back sees the running search or the last result.

A search names a new device by its discovery id. The first time Shelly Manager reads a host name from it, the host name
becomes its name, once, unless you saved a name before that. A device without any name gets its first host name too.
Devices that were in the list already and have a name keep it. A second-generation device normally reports no host name,
so it keeps the name it has and its page says **Not known**.

A device that got the old address of another device takes that address. The other record keeps its name, login and
settings and has no address until its device is found again. The list shows **Not known** as its address, its page
says "The address of this device is not known. Search for devices to find it.", the buttons that ask the device are
off, and nothing is sent to it.

#### Search by itself

With **Search by itself every 15 minutes** ticked, the server does the same search without a button: new devices
appear, a device that changed its address gets the new one, and the settings of each device found are read. It types
no login: it uses the stored one, or else the one a search tries without a typed login. The switch is on for a new
installation and off after an update of one that holds devices, or ran a search or a check of all devices before. The
setting `discovery.automatic: false` (`SHELLY_DISCOVERY_AUTOMATIC=false`) takes the switch away, and the server never
searches by itself. A [session that sets up new devices](wifi-agent.md#6-set-up-new-devices-in-the-web-page) searches
for the devices it waits for also with the switch off, but not with that setting.

A device that refuses the login gets it again at each search, so 96 times a day, and a first-generation device gets it
unencrypted each time. Where the base template cannot be read, no search starts by itself, and the page says so.

The page reads the state once a minute. The **Last check** line of a check of all devices stays above the result of a later search. **Last
change** names what a search last added and each device whose address changed, was lost or was found again, until a
later search changes something.
A search that ran out of time did not ask some addresses. The page says so while that search is the last run; **Last
search finished** below a later check gives only when it ended.

#### Read settings from a device

**Read settings from device**, on the page of one device (`/devices/:id`, card **Settings**), reads the settings
of that device into the manager. It writes nothing to the device. **Save Login** on the same page stores the login
and reads nothing; **change** beside **Login** shows it. Where the server
[searches by itself](#search-by-itself), its next search reads the settings with that login.

While the read runs, the button is disabled. You can leave the page meanwhile: back on it, the button stays disabled
until the read ends, and the result of a read that ended while you were away is not shown. Otherwise the page says
that the settings were read, or why not:

- A login is needed, or the saved login or the one Shelly Manager tried was refused: enter the device's login under
  **Login** (**change**, card **How Shelly Manager reaches it**) and press the button again. A refused saved login stays
  stored. Where none is stored and the device is recorded as asking for one, the read tries the one a search tries
  without a typed login.
- The base template could not be read: no settings are read. See the server log.
- No answer: the device did not answer in time.
- The record has no MAC address, or another device answers at its address: nothing is read. So it is where what answers
  asks for a login before it says who it is, which no Shelly does. **Search for devices** on the Devices page corrects
  the record. For a record without a MAC address, first check that its address is still this
  device's: the search gives the record the MAC address of whatever answers there.
- The read took too long: it can still finish. Wait a little before you press the button again.
- The settings could not be read: any other failure.

**Check now**, under **Bulk Operations** on the Devices page, reads each ticked device the same way.

#### A device that sleeps

A device on a battery is awake only for a few seconds at a time. Where the read of a device page gets no answer, the
page offers, above its tabs:

- **Read it when it wakes**: the server asks the device about once a second and reads it at the first answer.
- **Send when it wakes**, where something saved here was not sent: at the first answer the saved settings are sent as
  **Send to device** sends them, those saved at that moment, and the device is read. The press holds until the device
  woke and the job is done, you press **Stop waiting**, or the time is over, also where you send in another way
  meanwhile. Where nothing is unsent then, the device is only read. Once the device confirmed this send, what you save
  next waits for a new press. A send goes only to the device it was pressed for: where the record got another MAC
  since, or had none when you pressed, nothing is sent, and you press it again. An
  [import of a devices file](devices-file.md#import-a-file) that changes the device's settings also ends the send; the
  device is still read, and you press Send again.

The button on the device wakes it at once. Without it, the server waits for the next time the device wakes by itself,
for at most three hours. You can leave the page: back on it, the page says that the wait goes on, until when, and how
it ended. **Stop waiting** ends it. A send that has started is not cut off.

A device that stops answering during a try is waited for again, and a send then starts from the beginning. An answer
that is not this device's, a refused login or settings that cannot be sent end the wait. The page says how a wait ended
for 24 hours. Nothing is set on the device for this, and putting a backup back or restoring one starts no wait.

#### Settings a device cannot take

In the form of a template for all models, a setting that Apply can write on some model, but that not
every device of yours can take, has a note, for example **Not on: Shelly i3 (1 device), 1 Shelly Plug S with older
firmware**. A section or list a type lacks as a whole has the note once, under its header. **Which devices?** names
the devices with the older firmware. The note blocks nothing. Apply can still refuse a value, or a setting on one
device. For a second-generation type the note goes by what Apply writes on that generation, not by the parts a model
has. A device whose type Shelly Manager cannot tell is named nowhere, and the form says how many there are. The JSON
View has no notes, and neither have the fields inside a list that the form shows as JSON.

The firmware of a first-generation device is known from the last reading of its settings. A device with no reading
or with one that cannot be used is never called unable for its firmware, and the form says how many there are of a
known type. A firmware update shows after the next reading. Older firmware is judged only by the settings that a send
may leave out: eco mode, discoverable, the two LEDs, CoIoT, the time server, MQTT clean session, keep alive and
update period, Wi-Fi roaming and the Wi-Fi recovery restart. Where the last reading of a device lacks one of these in
a template, its model has it and Apply does not refuse it, **Devices for this template** and **Add a template…** say
so. A send leaves a setting that the device still lacks out and sends the rest.

A first-generation model also does not have every part, such as a relay, a light, a roller, the LEDs or power
metering. Where the model of the device is known and a template or a device holds a setting for a part that this model
lacks and another first-generation model has, a send leaves it out and sends the rest. A setting that no model takes is
still refused. The **Settings** tab, **Settings that differ**, **Devices for this template**, **Add a
template…** and the answer of the send say **Not on this model** and name it, and it does not count as a difference.
This never leaves out a login, Wi-Fi, MQTT, a device name or an action (what an older firmware lacks is the rule
above). A value that Apply refuses for a part that the model has is still refused. A second-generation device is not
treated this way. Where a first-generation device has the part but not the channel, such as a second relay on a
Shelly 1, the entry is not left out: it is refused, and nothing is written.

#### Settings no device can take

The form of a template for all models shows a setting when at least one of your devices can take it,
by its type and firmware. **Also show settings none of your devices can take**, with their number, brings the others
back. It is off each time the form opens. A setting the template holds always shows. With no device of a known type
there is no such switch and nothing is left out for your devices. Saving keeps what the template holds.

The form of a template also leaves out a setting that Apply writes on no model, and a group or section with nothing
left. A template made for one model that Apply supports leaves out what Apply cannot write on that model. Where
the template holds a value there, the form shows it, says that the template cannot be used until you remove it,
and has **Remove**. For the time zone under **Device Settings** and the settings under **System Settings ›
Location** it adds that the same setting under **Location** works. A saved password that is empty counts as a
value the template holds where no device can take the field. The JSON View shows everything the template holds,
except other saved passwords and saved action addresses.

#### Set up new devices

The **New devices** page starts and stops a session that gives every new device a Wi-Fi agent sees the Wi-Fi of one
template, and lists each device with its state. A line above the session says when a Wi-Fi agent waits for your
approval or none is online, and links to the **Wi-Fi agents** card on the **Admin** page, where you approve, reject
and pre-approve agents. **Earlier set-ups** opens the list of set-ups, with a filter by status. With **Ask before each device** on, a device gets it only after you
press **Set up**, and **Change for this device** gives that one another name, template, Wi-Fi or login. Where the server has a router, **Reserve an address for each device** has the server [try to reserve one on it](router.md#reserving-for-each-new-device-of-a-session) for each new device. Under **Devices set up lately** you name the devices that were set up. See [Set up new devices in the web page](wifi-agent.md#6-set-up-new-devices-in-the-web-page).

#### Which devices can take a template

A new template asks **Which devices can take it?**: **All models**, or **One model**, which then asks for the model.
You choose the devices yourself after the save, on the page of the template. The answer cannot be changed later. The
list of templates has a filter with **All templates**, **For all models** and one entry for each model that a listed
template is made for.

#### A base template for every new device

The list of templates has the columns **Devices** and **Fits**. **Devices** says how many devices use the template,
and a click on a count, **none** included, opens the page of the template at **Devices for this template**. It says
**not known** in every row when the server cannot count them, for example because the stored list of templates of one
device cannot be read; the server log then names that device. **Fits** says **No settings yet** for a template without a
setting; where such a template is made for one model, **Only** with the model stands beside its name. Else **Fits** says **Only** with the name of the model for a template made for one model, and for any other template
**Fits every device**, **Does not fit every device** or **Could not be checked**.

The page of a template has a card **Every device**, unless the template is made for one model. It says
**Fits every device**, or **Does not fit every device** and one line for each setting that some device would refuse,
with what refuses it. For a template with nothing in it the card says neither. It also has a line for each setting that a send leaves out on some models, which does not count
against the fit ([what a model lacks](#settings-a-device-cannot-take)). A template that does not fit can still be
saved and used on the devices that take it.

A template that holds a setting name Shelly Manager does not know, as an import can bring, **Could not be checked**;
the card names it. Such a template cannot be made the base template. One that already is keeps the mark, and its card
says why; a search, a check and a read still try its login.

**Use as base template** on that card marks the template as the base template. A search, a check and a read of a
device try its login (see [Search for devices](#search-for-devices)). A
[session that sets up new devices](wifi-agent.md#6-set-up-new-devices-in-the-web-page) chooses this template
first: the devices get its Wi-Fi, and its other settings once they joined. One template holds the mark, so marking another moves it. **Stop using as base template**
takes it off, and the list shows **Base template** beside the name. The button is off, with the reason, for a
template that holds no setting, does not fit every device or could not be checked, names a Wi-Fi network without a
saved password, or switches the access point off and also gives a Wi-Fi name or password.

A later change to the marked template is saved as any other and keeps the mark. The card then says that it can no
longer be the base template, and why. Deleting the template removes the mark.

To make a base template that every new device can take, make a template for all models with only
settings such as these, and read its **Every device** card:

- Wi-Fi: the network name and its password, with DHCP. Give the password with the name. A send that moves a device
  to another network is refused without one. **Fits every device** does not say so, but **Use as base template** is
  off.
- The login, with the user name `admin` and a password. A first-generation device takes a password of at most
  50 bytes: 50 plain letters and digits, fewer with letters such as é, which take two. A second-generation device
  does not take a login change and a move to another network in one send.
- MQTT: on or off, server, port, user and password. Leave the client ID out.
- The time server, and time zone and coordinates under **Location** (not under **System Settings** or
  **Device Settings**).
- Cloud, eco mode and discoverable.

Leave the access point out of a base template. A new second-generation device has its access point on and no
network yet, so it refuses "off". A device that is on a network does not take "off" in one send with a new Wi-Fi
name or with a password. "On" needs a password with it, unless the access point already runs or has one. The lines about
every device say neither.

A fixed address does not fit, because two devices cannot share it. Leave out a static Wi-Fi mode without an
address too: the card does not refuse it, because a send passes it on, and what a device then does is not known.
The card does name a static Ethernet mode. Parts such as a relay, a cover, a light or Ethernet do not fit,
because not every second-generation device has them. "Second generation" on the card includes the later generations.

The card goes by the template and the model. It cannot see the state of a device, so a send can still refuse:

- on the second generation, a setting that old firmware does not know (on the first generation, a send leaves out
  and names the ones Shelly Manager knows old firmware lacks, such as eco mode);
- a setting that does not go with the mode or profile the device is in, such as an input setting on a device that
  is in roller mode;
- a setting for a part, input or light the device does not report;
- an input mode on a device where the inputs and switches are wired another way;
- **Leading Edge** on a Dimmer 2 that has not detected its pulse mode;
- an Ethernet setting that could cut Shelly Manager off from the device.

#### The devices of a template

The template page (`/templates/:id`) lists every device under **Devices for this template**:

- **Uses it**: the devices that have the template, each with **Remove**.
- **Can take it**: tick one or more and press **Assign selected**. The template is added last: it is merged after
  the device's other templates, and the device's overrides after it.
- **Cannot take it**: the template is made for another model, adding it would make Apply refuse a setting it does
  not refuse now, or the device's stored settings give no generation. The line says which, names each setting and
  says what to do: remove it from the template, or complete a half filled in login or leave the login out. Where
  the template does not hold a setting and another template or the device's own settings do, the line says that,
  but only when this is known for every such setting on the line.
- **Could not be checked**: a stored record of the device or of one of its templates cannot be read, or the check
  itself fails. The line says which. A device that already uses the template stays under **Uses it** with the same
  line.

A line that starts **This device already cannot take, also without this template** names settings Apply refuses
with and without it. A device of another model that does not use the template is not checked against it: where
Apply refuses one of its settings today, it has a line that starts **This device already cannot take**. What a
device has today is its stored configuration, which is what Apply sends.

Assigning and removing only change what is stored: nothing is sent to a device before Apply, and Apply reads the
device and may still refuse.

#### The device page

One page per device, `/devices/:id`, with three tabs. Above them it names the device, shows its stored status and
how many settings differ, and holds **On**, **Off** and **Restart**. A device recorded as online that was not
seen recently shows as **not seen recently**; any other recorded status is shown as it is.

**Opening the page reads the device**, once, on whichever tab, and keeps what was read. **Refresh** on the Overview
and **Read again** on the Settings tab read it again. This holds for a device shown as offline too: one that is off then does not answer, and the page says so.

The number at the top, on the **Settings** tab, on the Overview and above the settings table is one number: the
settings of the last reading that differ from what is set here. While the device is read, the page says
**Checking for differences...** and gives no number. After a read that failed it gives the number of the older
reading with its date and why there is none newer, and the Settings tab shows no number beside its name.

- **Overview** has five cards:
  - **This device**: the name, the host name, the description, the model, the address and the hardware address. The
    name and the description are what you can change here: type, then press **Save** (or Enter in the name box); Escape
    or **Cancel** drops what you typed. One **Save** takes both. Once you pressed it, neither takes the save back. Both
    are kept in Shelly Manager and are not sent to the device; a description can be 500 characters long. The host name
    comes from the last reading that held one, and is **Not known** before that. Where the last read found another name
    stored on the device, a line says so. Where the server has a router, **Reservation** says what the
    [router](router.md#what-a-device-shows) reserves for the device, and **Reserve an address** [makes or changes
    that reservation](router.md#reserving-an-address). Optional, and only for OPNsense: everything else works without a router.
  - **Now**: what the device answers when the page asks it, and the time of that answer.
  - **Settings**: how many settings differ. For up to three of them it says what is **set here** (what Shelly
    Manager is set to send) and what the device has. Of a secret it names the setting and shows no value.
  - **How Shelly Manager reaches it**: the address and the stored login, which **change** opens.
  - **About**: the firmware, with its date where the device gives one, when the device was added, when it was last
    seen and what it can do. **Check for update** is beside the firmware, see [Firmware update](#firmware-update).
- **Settings** (`/devices/:id/settings`): the templates in use, the settings table, **Send to device** and the
  section **On the device**.
- **History** (`/devices/:id/history`): two columns.
  - **What was set here**: the versions of the desired configuration, newest first, each with what it changed.
    A new value of a password that was already set is not seen here: the stored versions hold every secret
    masked. **Go back to this** rolls back to a version. **wanted now** marks the newest one where it is what Shelly Manager
    is set to send; it does not say what the device has.
  - **What the device had**: the first read and each read that found a change, in the words of the form. Not every
    change has a name in the form. Where a row names changes in the words of the form, **Show** also lists every
    changed setting under the device's own name, above everything that the read stored. Where no change has a name in
    the form, the row itself shows the device's own names instead. Only the newest 50 stored records are listed.
  - Anything else that was stored (a template, an edit, settings that a read replaced, a read that changed no setting) is under **Other stored
    records**.

A change that is not saved stays while you look at another tab. It is dropped when you leave the device page. The old
addresses `/devices/:id/config` and `/devices/:id/config/history` open the tab that holds what they showed.

#### Firmware update

**Check for update** asks the device whether it finds newer firmware. The device may ask Shelly's servers for that.
**The device knows of no newer firmware.** is what the device says, not proof that there is none. Where the device
offers a version, **Update firmware** asks you once more, and then asks the device one time to install it. The
device restarts, its output can go off, and it must stay powered.

Where a first-generation device offers nothing, Shelly Manager reads Shelly's list of firmware over the internet
(`api.shelly.cloud`) and looks up the model that the device names. A newer version there is offered with the words
**The device finds no newer firmware itself.**, and **Update firmware** gives the device the address of Shelly's
file. The list names one version for each model, and an old device may not take it: not in one step, or not from
Shelly's server. Where the list cannot be read, the page says so; an update that a device offers itself does not
need the list. A second-generation device is asked only itself.

Nothing is sent where the device has another version by then, or where the offer you agreed to is gone: the
device's own, or the one in Shelly's list.

Where the update may have started, the page follows it for up to about 5 minutes and waits 5 seconds before each read of the
device. It does not follow a request that the device refused, such as for its login. Only the version the device
reports says how the update ended:

- **Updated to …**: the device reports another version and no longer says that it is updating. Its settings are read
  again.
- **Not updated.**: it still answers and reports the old version at the end. You can try again. After a version from
  Shelly's list, the old firmware may be unable to take the file from Shelly's server.
- **Not known**: it does not answer, or it still says that it is updating. Check power and Wi-Fi, then press
  **Check for update**.

Do not use **Send to device** before the page says how the update ended: a send is not stopped during an update.
Closing or reloading the browser stops the following, not the update; **Check for update** then shows the version
the device has. A second-generation device does not say that it is updating, so after a reload, or from a second
browser, wait 5 minutes before you ask for the update again. One update does not always bring the newest version.

#### The templates of a device

The line at the top of the Settings tab says where the values come from: the device's templates by name, in their
order, then what is set on this device. A later template wins over an earlier one, and the device wins over all.

- **Add a template…** lists the templates the device does not use. It is added last. One the device cannot take
  cannot be picked, and the line under it says why, in the words of the template page. Where settings are the
  reason, **Open the template** goes to it. The list is checked each time it opens; the device is not contacted.
- **×** takes a template off the device.

Both are stored at once, and nothing is sent to the device before **Send to device**. Changes not saved in the table
stay. Both are off while settings are saved or sent, and an open list closes then: open it again for new answers.

#### The settings table

The table below lists every setting of the device's model: what is set here and from where (a template or
this device), what the device held when it was last read, and the state. Read it before you send.

- The server judges each setting, as apply pairs it. The states are **Same**, **Differs**, **Not set here** (Shelly
  Manager leaves it on the device alone), **Not checked** and **Not read yet**.
- A password is never shown and never checked: the device does not give it back. Actions set here are not in a
  reading, so they are not checked either.
- Settings are grouped by section. A group with a difference is open; the others are closed lines that name what is
  set. The **i** beside a name shows its technical name. **What the device also reports** holds what the model has no
  setting for.
- Above the table: how many settings differ and when the device was read. **Read again** reads it once more and
  loads the tab anew. Where a send is offered, one sentence says what it would change.

**Changing a setting.** Type or pick in the **Set here** column. A grey value is the template's, and its name stands
beside it. To stop setting a value on this device, empty the box, pick **Inherited** or **Not set**, or press
**Reset**. A saved password shows as an empty box: type to replace it. Deleting what you typed keeps the saved one;
**Reset** removes it. A value that another setting puts there (a port in the server address) has no box.
Where the password comes from a template and this device names another MQTT server or Wi-Fi network than the
template does, a note under the password box says so. Saving and sending do not change with it.

A list of values, such as schedule rules, takes one value per line; **Use an empty list** sets none over the rules of
a template. **Actions** are one box of JSON in their own group, each with `name`, `index`, `enabled` and `secret_urls` in that
spelling. A saved address shows as `********`, which stands for
the saved addresses only while the action keeps its name and channel. To add an address, rename the action or move
it to another channel, enter all its addresses again; until then saving is off. To stop setting the addresses of one
action, take its `secret_urls` out of the box. An action that is listed twice (one `name` and `index`) cannot keep its
saved addresses: saving is off, or the save is refused with a message that names the action. List it once and type the
addresses again, or give it `"secret_urls": null` to save it without them. `"secret_urls": []` is different: a send
then clears the addresses on the device.

Something set on this device that the table cannot edit still has its line, with **Reset** (**Reset the list** for a
list whose channels cannot be told apart). **Reset everything set on this device** below the table marks all of it
for removal: the bar names each change, and nothing is written before you save.

A relay, an input or a light is changed in its line too, also on a device where nothing is set on a channel yet. A
channel the reading does not hold and nothing is set on has no lines, and a channel the device does not have is one
line of text. Where a Shelly 2.5 in relay mode has one power limit for all channels, the empty box of each channel
shows it, marked **all channels**. A number typed only in part ("1e") in a box of the table is not saved: the saved
value stands, and saving and sending are off until you complete it or press **Discard**.

While something is changed, a bar at the foot of the tab names each change, old and new (a password only as "new
password"). **Save and send to device** saves here and then sends. **Save only** saves here; nothing is sent to the
device. **Discard** drops the changes. A save reads the saved settings again and is refused when they changed since the
page read them; a password changed elsewhere cannot be seen. A refused save sends nothing.

**Sending.** A send writes everything set here to the device, not only the changes, except a setting the device does
not have (below). The bar names up to five other
settings that differ on the device by its last reading and counts the rest, or says that this is not known. It warns
where a change, or a setting that goes along, can cut the device off from Shelly Manager. The device never shows its
Wi-Fi password, so a password set here is warned about only while something saved here was not sent yet, the device is
known to differ, or the reading is not known. Without a change not saved,
**Send to device** at the top of the tab does the same send. It is there while something saved here was not sent yet,
or the reading shows a difference. Neither button asks a question first.

An older first-generation device does not have every setting, such as eco mode or CoIoT on old firmware. Such a setting
is left out of a send and the rest is sent. A sentence above the table and at the end of the send names each one, and
its line reads **Not sent** and **Not on this device**.

The foot of the tab then says what came of it, until you press **Dismiss**, change something or send again:

- the device took it, and what it shows matches;
- nothing was written, because nothing is set here any more (the device keeps what it has), or because the device has
  none of what is set;
- the device did not confirm all of it, or reading it back does not match, with each line the server names;
- it was not sent, with the reason;
- it is not known whether the device took it, for example after a change of network or where no answer came back.

The server's warnings stand under it. A device that was restarted is named as restarted. After a move to another device
or page, the end is shown as a notice that names the device.

If the list of settings cannot be loaded, the table says so and offers **Reset** only. **Read again** tries again.

#### On the device

The section **On the device** of the Settings tab holds the last reading of the device. Opening the device page
reads it, as above. **Read again** above the settings table reads it again. A read that fails keeps the last reading
and says why.

- The section gives the date of the reading; its settings stand in the settings table. **Everything the device
  reported, in its own names** holds the whole reading.
- Above it the section says what changed since the reading before. It names two dates, not who made a change. A
  changed secret is listed as changed and not shown. The device's clock, counters and on/off state are not changes.
  Where the server cannot compare the two readings, the section says that the change is not known.
- A stored configuration that did not come from the device (a saved edit, a restore) is not shown as a reading.
- After a send the section marks the old values and reads the device again. Where the device did not answer and
  nothing was sent to it, the section keeps its reading and the device is not asked again. While the device is being
  read, sending is off and the tab says why.

#### Templates from a device reading

**Create template from this import**, in that section, opens a dialog that makes a configuration template from the
reading.

- The dialog reads the import in its typed form and lists the sections that a template for this model can hold.
  `wifi`, `network` and `auth` start unticked, because they hold the network and the login of one site. The
  other sections start ticked.
- Secrets are never copied. The server sends each saved secret as `********`, and the dialog drops every such
  value and names the secrets it left out. Set a secret on the template page after saving. The server also
  drops a `********` it receives in a new template.
- A value that the form does not offer for this model is left out too, and the dialog names it: for example an
  input mode that the device holds and that apply refuses.
- A setting that the model's schema marks as one Apply cannot write, or can write only in part, is left out, and
  the dialog names it: for example the cloud server of a Shelly i3. A whole section that the model lacks is left
  out without a name.
- What is one device's own is always left out, so one template does not give every device the same identity:
  the name, hostname, MAC, MQTT client id and topic prefix, the login realm, the access-point name, the name of
  each relay and input channel (the channel ids stay), the latitude and longitude (the time zone stays), and
  every static address (the address mode goes with it).
  A password slot is left out whatever its value, so an empty password never reaches a template.
- The dialog reads the import through the server's typed form. For a second-generation device that form holds
  the device name and time settings, the Wi-Fi station and access point, MQTT, cloud, and the switch and input
  channels. A setting with no typed home, such as the Bluetooth, WebSocket or script settings, is not offered; the
  typed form names each such top-level key in its `conversion_info` warnings, and does not name a single setting
  inside a key it reads. The sections you can tick are still those that the device's schema lists.
- Enter a name and a description. **Which devices can take it?** starts at **One model** with the model of the
  device's schema (`GET /config/schema?device_id=...`) when the server lists it (`GET /config/device-types`);
  otherwise the template is for all models. A refusal from the server shows its
  reason, and the field list when the server names fields. After a save, the dialog says **Template saved** and links to the new template; it goes nowhere by itself. If you leave the page while the save runs, a notice says whether it went through.

#### Common settings

**Common settings** on the Templates page (`/templates/common-settings`) compares the last imported configuration of
several devices and offers what they share as a template.

- Choose the devices: all devices (chosen at first), all devices of one model, or a hand pick, which has **Select
  all** and **Select none**. One comparison takes at most 200 devices. **Compare** reads each device's import
  through the server (`POST /config/common-settings`), which never contacts a device.
- The page says how many devices were compared and names each device it skipped, with the reason (no import, or the
  device does not exist). A device with no import is never counted as agreeing. One device is not a comparison.
- The shared settings are those equal on every compared device. Secrets are never compared or shown, even a password
  that is the same on every device, so type the Wi-Fi, MQTT and login passwords in the template. What is one
  device's own is left out as in the dialog above. A list, such as the relays, is shared only when all devices have
  the same number of entries, and then entry by entry. The MQTT broker is shared only when both its server and its
  port are the same.
- Below them, **Settings that differ** names each setting, the most used value and the devices that hold another one,
  or each value with its devices where none is used more. It also names devices that do not hold the setting. A line
  shows at most three values and five device names for each, then how many more there are.
- Two closed lists follow: settings only some device types have, and settings that are the same on every device that
  has them but go into no template, with the reason. For second-generation devices the server cannot say that a type
  lacks a setting, so such a device is named as not holding it.
- **Create template from these** opens the same dialog as above. A section that is only partly common is marked with
  how many settings are left out, and is saved without them. **Which devices can take it?** starts at **One model**
  when all compared devices have one model that the server lists (`GET /config/device-types`), and at **All models**
  otherwise. Where all have one model
  and one generation, the dialog checks the settings against that form.
- A second-generation import offers only the sections that the typed form reads (listed in the section above); its other top-level keys are not compared.

### Responsive Layout

The UI has one layout for every screen size. There is no separate phone design.

- The top bar wraps to more rows when the screen is too narrow for one. Every link, menu and admin key button stays on screen.
- At 768px and narrower, the menu links sit below the name and the admin key buttons, and an open menu spans the screen, with a small margin at each side.
- At 768px and narrower, the Metrics page stacks its columns.
- Pages with wide tables or filter rows can still be wider than a phone screen. Scroll sideways to see the rest.

## Backups

The **Backups** link in the top bar opens one page (`/export/backup`). The breadcrumb is `Home > Backups`.
The old addresses `/export/history`, `/export/<id>`, `/import/history`, `/import/<id>`, `/export/gitops` and
`/plugins` lead to it.

**Make a backup** makes one SQLite file that holds all data, passwords included: download it and keep it as you
keep a password. **Options** holds **Include passwords**, on at first, the name, the description, the compression
and, with SQLite, the **Output Directory**. With **Include passwords** off, the file holds no password, key or token.
Texts with an `@`, such as e-mail addresses, are left out too. What stands after a `?` in an address, such as a token,
stays in the file. The list marks such a backup. If the backup is not made, the page says why beside the button.

With PostgreSQL or MySQL the server copies the database into that SQLite file, with all data except the stored
export files and their entries: the files made earlier on this page are not in it. **Restore** puts the data of
the file back into the server's own database. The server keeps the file itself and removes it when a newer export
is stored and it is older than 30 days, or when 50 newer ones are there.

### Restore

With PostgreSQL or MySQL a backup's **Restore** button opens a window that says when the backup was added to the list, how many devices and templates it holds, and how its devices differ from those there now. **Put back** then replaces everything with what the file holds, at once, except the list of backups and exports with their files, and the setup of new devices: on a new installation, approve the agent there again. Putting it back contacts no device; timed searches and the scheduled check then follow what the file holds and the settings of the server. A backup of what was there is kept first, under the name "Before putting back …"; where the database refuses the file's data, nothing is changed and that copy is removed again. Where the server cannot tell whether the backup was put back, the page says so: look at the devices before you try again. The cleanup after a put back keeps the backup that was put back. A file that unpacks to more than 1 GiB cannot be put back. Stop any other server on the database and end a running setup of new devices first, and wait until no device of a setup is still being configured.

With SQLite, a backup's **Restore** button opens a dialog. **Check backup** confirms that the stored file is still there and can be opened (its size and record count are shown; the contents of a file with passwords are not read, except that on a database with the key table the check unpacks and opens the file and reads which key it has; the restore can still refuse it); **Stage restore** then runs the server's full checks and keeps a copy, and the live database is not touched. A restore is applied when the server next starts, so restart the server. In Kubernetes the base Deployment stops the old pod before it starts the new one; a Deployment on a rolling update must be scaled to 0 and back to 1, because a restore is never applied under a running server (see the export and import guide). The page shows a staged restore with a **Cancel restore** button, and after the restart the result of the last restore.

Where a backup's passwords are encrypted with another key than the server's, the window asks for the
**Old key** and offers **Restore** and **Restore without the passwords** (see [the export and import
guide](export-import-system.md#a-backup-of-another-key)).

A restore of a backup without passwords keeps the ones saved here (see [the export and import
guide](export-import-system.md#a-backup-without-passwords)). Before you say yes, and again after, the window lists under
**These need a password:** what stays without one; afterwards the Devices page lists what you can type again under
[Passwords to enter again](#passwords-to-enter-again). Restore such a file only with this version or a newer one.
A changed file can name other servers, so restore only a file you trust.

### Put a backup file back

A backup is not imported here. **Upload a backup file**, beside **Make a backup**, takes a `.sqlite`,
`.sqlite.gz` or `.sqlite.zip` file of at most 32 MiB from your computer and adds it to the list of backups, marked
**Uploaded from a file**. Nothing is restored until you press **Restore** on that entry. The file is checked before
it is added, and a refused file adds nothing. While an upload runs, a put back waits or says that something is
still running. A proxy in front of the server must allow a request of 33 MiB.

### Devices and templates as a file

This part makes and imports the [devices file](devices-file.md).

## Metrics Dashboard

### Real-time Metrics Interface

#### Dashboard Layout

**Navigation**: Metrics

**Dashboard Sections**:
- **System Overview**: System health and status
- **Export/Import Metrics**: Operation statistics and trends
- **Device Metrics**: Device status and performance
- **Performance Monitoring**: System performance indicators

#### WebSocket Integration

The metrics dashboard uses WebSocket for real-time updates:

```typescript
interface MetricsMessage {
  type: 'dashboard' | 'alert' | 'update'
  timestamp: string
  data: {
    system_status: SystemMetrics
    device_metrics: DeviceMetrics[]
    export_stats: ExportStatistics
    import_stats: ImportStatistics
  }
}
```

**Real-time Features**:
- **Live Updates**: Metrics update in real-time
- **Alert Notifications**: Visual alerts for important events
- **Performance Graphs**: Live performance charting
- **Status Indicators**: Real-time status changes

#### Dashboard Widgets

##### System Status Widget
```vue
<SystemStatusWidget
  :metrics="systemMetrics"
  :show-details="true"
  :refresh-interval="5000"
/>
```

Features:
- CPU, memory, and disk usage
- Service health indicators
- Uptime and availability metrics
- System load and performance

##### Export/Import Statistics Widget
```vue
<ExportImportStatsWidget
  :stats="exportImportStats"
  :time-range="timeRange"
  :show-trends="true"
/>
```

Features:
- Operation success rates
- Performance trends
- Volume statistics
- Error rate monitoring

##### Device Health Widget
```vue
<DeviceHealthWidget
  :devices="deviceMetrics"
  :show-offline="true"
  :alert-thresholds="alertConfig"
/>
```

Features:
- Device online/offline status
- Performance metrics per device
- Alert conditions and thresholds
- Health trend analysis

## Notification System

### Notification Management Interface

#### Notification Configuration

**Navigation**: Notifications

**Configuration Sections**:
- **Channels**: Configure notification channels (email, webhook, Slack)
- **Rules**: Define notification rules and triggers
- **History**: View notification history and delivery status
- **Testing**: Test notification delivery

#### Channel Configuration

**Create Channel** on the Channels page asks for a name, a type and, under the type, the fields below.
Changing the type clears what was typed for the type you left. The server decides whether a config is
valid, and when it refuses one the form shows its reason (for example, "email config must have at least
one recipient").

- **Email**: Recipients (required; one per line or separated by commas) and an optional Subject. The SMTP
  server is set on the server, not per channel.
- **Webhook**: URL (required), Method (POST, PUT or PATCH), Headers as name and value rows, and an optional
  Secret that signs each payload.
- **Slack**: Webhook URL (required), and an optional Channel and Username.

The server never shows a stored credential again: the URL, the headers and the secret read back as `********`.
They are write-only.

**Edit a channel** on its own page (Edit on the list, then the Edit button there). The form has the same
fields as the create form for the channel's type; the type, name and description do not change. Each stored
credential (the URL, the headers, the secret) shows a "Keep the stored ..." box, ticked: while it is ticked
the stored value stays as it is, and untick it to type a new one. Unticking the headers and leaving no row
removes all headers, and unticking the secret and leaving it empty removes the secret. Save shows the
server's reason when it refuses the config and keeps what you typed; Cancel drops it and sends nothing.

A message template, a webhook timeout and retries, and the Slack icon are not in the form. The server uses
its defaults, and a save leaves any value of them as it is.

#### Notification Rules

##### Rule Configuration Interface
```vue
<NotificationRuleForm
  v-model="ruleConfig"
  :channels="availableChannels"
  :triggers="availableTriggers"
/>
```

Features:
- Trigger condition configuration
- Channel assignment
- Rate limiting settings
- Schedule configuration

##### Rule Testing
- **Test Notifications**: Send test notifications to verify configuration
- **Condition Simulation**: Simulate trigger conditions
- **Delivery Verification**: Verify notification delivery
- **Performance Testing**: Test notification performance under load

## Accessibility Features

### WCAG 2.1 AA Compliance

The UI is designed to meet WCAG 2.1 AA accessibility standards:

#### Keyboard Navigation

**Navigation Features**:
- **Tab Order**: Logical tab order throughout the interface
- **Skip Links**: Skip to main content links
- **Focus Indicators**: Visible focus indicators on all interactive elements
- **Keyboard Shortcuts**: Consistent keyboard shortcuts for common actions

**Interactive Elements**:
- **Button Accessibility**: All buttons properly labeled and accessible
- **Form Controls**: Proper labeling and description of all form controls
- **Modal Dialogs**: Proper focus management in modal dialogs
- **Menu Navigation**: Full keyboard navigation of all menus

#### Screen Reader Support

**Semantic HTML**:
- **Proper Headings**: Hierarchical heading structure (h1-h6)
- **Landmarks**: Proper use of landmark roles (main, nav, aside)
- **Lists**: Semantic list markup for grouped content
- **Tables**: Proper table headers and captions

**ARIA Attributes**:
- **Labels**: aria-label and aria-labelledby for complex elements
- **Descriptions**: aria-describedby for additional context
- **States**: aria-expanded, aria-selected for dynamic content
- **Live Regions**: aria-live for dynamic content updates

#### Visual Accessibility

**Color and Contrast**:
- **Color Contrast**: Minimum 4.5:1 contrast ratio for normal text
- **Color Independence**: Information not conveyed by color alone
- **High Contrast Mode**: Support for high contrast themes
- **Color Blindness**: Interface works for color-blind users

**Typography**:
- **Font Sizing**: Scalable fonts that work up to 200% zoom
- **Line Height**: Adequate line height for readability
- **Font Choices**: Clear, readable fonts throughout
- **Text Spacing**: Adequate spacing between text elements

### Accessibility Testing

**Automated Testing**:
- **axe-core Integration**: Automated accessibility testing in development
- **Lighthouse Audits**: Regular accessibility audits
- **Pa11y Integration**: Continuous accessibility monitoring
- **ESLint Rules**: Accessibility linting rules in development

**Manual Testing**:
- **Screen Reader Testing**: Regular testing with NVDA, JAWS, VoiceOver
- **Keyboard Testing**: Comprehensive keyboard-only navigation testing
- **Mobile Accessibility**: Testing with mobile screen readers
- **User Testing**: Regular testing with disabled users

## Troubleshooting

### Common UI Issues

#### Performance Issues

##### Slow Loading
**Symptoms**: Pages load slowly or appear to hang
**Causes**: Large data sets, network issues, server problems
**Solutions**:
1. Check browser network tab for slow requests
2. Verify server status and performance
3. Clear browser cache and cookies
4. Disable browser extensions temporarily

##### Memory Issues
**Symptoms**: Browser becomes unresponsive, high memory usage
**Causes**: Memory leaks, large data sets, browser limitations
**Solutions**:
1. Refresh the page to clear memory
2. Close unnecessary browser tabs
3. Check for browser memory leaks in developer tools
4. Reduce data set size or use pagination

#### Form and Input Issues

##### Validation Errors
**Symptoms**: Form validation fails unexpectedly
**Causes**: Client-server validation mismatch, network issues
**Solutions**:
1. Check browser console for validation errors
2. Verify form data matches server expectations
3. Try submitting with minimal required data
4. Check network connectivity and server status

##### File Upload Issues
**Symptoms**: File uploads fail or hang
**Causes**: File size limits, format restrictions, network issues
**Solutions**:
1. Check the size: 32 MiB for a backup file. A proxy may allow less
2. Check file format is supported
3. Try uploading a smaller test file
4. Check network connection stability

#### WebSocket Connection Issues

##### Connection Failures
**Symptoms**: Real-time updates not working, WebSocket errors
**Causes**: Network issues, server problems, authentication issues
**Solutions**:
1. Check browser console for WebSocket errors
2. Verify admin API key configuration
3. Check network firewall and proxy settings
4. Try refreshing the page to reconnect

##### Authentication Issues
**Symptoms**: WebSocket connection denied, 401 errors
**Causes**: Missing, wrong or rotated admin API key
**Solutions**:
1. Open the "Admin key" dialog from the header and enter the current key. The dialog also opens by itself on the first refused request.
2. If the dialog says "That key was not accepted.", the server does not know that key; check it with the administrator, then enter it again and reload the page.
3. The browser remembers the key: a new tab or a restarted browser does not ask again. "Forget key" in the header removes it, for every open tab. So does a refusal of the key by the server. On a shared computer, use "Forget key" when you are done.
4. On the Metrics page, a socket the server refuses at the handshake shows no error; open the dialog from the header, then reload.

A server can run without an admin key (`security.admin_auth: none`, see the installation guides). Then the header has no "Admin key" or "Forget key" button, the Admin page offers no key rotation, and New devices, its earlier set-ups and the Wi-Fi agents card only say that the Wi-Fi agent is switched off, unless the agent has [a port of its own](docker.md#the-agents-own-port): then they work, and anybody who reaches the page can approve an agent.

### Admin page: Scheduled check

The server can check the devices automatically: it reads each device that has saved settings and compares it with them.
The **Scheduled check** card sets this up, and each change saves at once:

- **Check all devices automatically** switches it on and off.
- **How often** is every hour, every 6 hours, every day or every week. The last two take a time of day, which is the
  time where the server runs; the card names its time zone. A time field saves when you leave it or press Enter. Where
  several servers use one database, give them the same time zone, or a daily check can run twice.
- A stored time that is none of the four is shown as it is and stays until you choose one of them.

The card shows the last and the next check, and links **Recent checks**. Where the configuration sets
`drift.scheduler_enabled` to false, in its file or in `SHELLY_DRIFT_SCHEDULER_ENABLED`, the card says so and nothing
can be changed there.

An earlier release had drift schedules. The upgrade makes the oldest one that was switched on the scheduled check, with
its time, and it then checks every device that has saved settings. It stays on only where at least one schedule that was
switched on has run, and the time it was next due after that run is still to come or at most 7 days past. So a server
that stopped running its schedules less than that long ago starts to read devices again. Otherwise the check is off. The
other schedules no longer run.

### Admin page: Router

The Router card on the Admin page has one button, **Test**. It asks the server to read the router of its settings
and says what it found. It changes nothing on the router. The answers and the settings are in the
[router guide](router.md).

### Admin page: Search for devices and Log

These two cards change three settings while the server runs. No restart is needed, every server of the same database
whose configuration does not fix the setting uses the new value, and it is still there after a restart.

| Card | What you see | Setting | What you can enter | Default |
|---|---|---|---|---|
| Search for devices | Networks to search | `discovery.networks` | one or more IPv4 networks, such as `192.168.1.0/24`, with commas between them | `192.168.1.0/24` |
| Search for devices | Wait for a device to answer | `discovery.timeout` | 1 to 30 seconds | 5 seconds |
| Log | Log level | `logging.level` | `debug`, `info`, `warn` or `error` | `info` |

The scan of the networks ends after at most 10 minutes; the multicast query and reading the devices that were found
come after that. At a wait of 5 seconds, a network larger than a `/20` may not be searched to its end, and then the networks after it in the list are
not asked.

Which value counts:

| Where the value is set | What the server uses | What the card shows |
|---|---|---|
| the settings file or a variable | that value | a lock and where the value comes from; no button |
| not there, but on this page | the value of the page | `Set on this page`, with **Change** and **Back to the default** |
| nowhere | the default | `Default`, with **Change** |

If you set a value on the page and the configuration fixes the same setting later, the configuration counts. The
card then says that the value of the page is stored and not used.

A search that already runs keeps the values it started with. With the level `warn` or `error`, the log leaves out
information lines, also many that these guides tell you to look for. The lines that the server writes before its
database is open follow the level of its configuration. Another server of the same database, whose configuration does not fix the level,
normally uses a new level within 5 seconds; a slow database, or a backup that is being restored on that server, makes
it later. A backup that you restore brings its own values of these three, and one without them leaves the
configuration or the default, which the cards then show.

### Admin page: Configuration

The Configuration card shows how the running server is set up. It is read only: change a setting where it comes from,
then restart the server. The three settings above can also be changed on their cards, without a restart, where no
configuration fixes them. The card gives the path of the settings file the server read, then each setting by the name the file
uses, with the value the server uses and where that value came from. The settings that are not at their default come
first; the others are folded under **At their default**. A value comes from one of:

- `default`: nothing set it, or the server puts its own value in place of what is set, such as for a zero;
- `settings file`;
- `variable SHELLY_…`: an environment variable, which wins over the file;
- `secret file (SHELLY_…_FILE)`: a file that variable names;
- `set on this page`: a value from the Search for devices card or the Log card;
- `changed on the Admin page` or `changed while the server runs`: an admin key that was rotated, or metrics that were
  switched off, since the start. The restart brings back what is configured.

A row that does not come from the default is marked. A key or password shows only as `set` or `not set`. Of a database
connection text the card shows the host, port and database name (for SQLite the file; the path of a local socket is
not shown), and of a router address the scheme, host and port. `set, not shown` stands for a value the card cannot show
safely, and `not used` for a setting that another one overrides. Of SQLite a plain path (letters, digits, spaces and
`/ . _ -`) or `:memory:` is shown, any other text is not, because it could be the connection text of another database. The connection limits and the database's log word are the
ones given to the database, which can use others: SQLite keeps one connection, and an unknown word counts as the usual
level. The log level is the one the log uses. Settings that only the Wi-Fi agent reads are not listed.

### Debug Information

#### Browser Developer Tools

**Console Debugging**:
```javascript
// Enable debug logging
localStorage.debug = 'shelly-manager:*'

// Enable specific component debugging
localStorage.debug = 'export:*,import:*,websocket:*'

// View current debug settings
console.log(localStorage.debug)
```

**Network Debugging**:
1. Open browser developer tools (F12)
2. Navigate to Network tab
3. Filter by API requests
4. Check for failed requests or slow responses
5. Examine request/response headers and payloads

**Performance Debugging**:
1. Open Performance tab in developer tools
2. Record performance while using the interface
3. Look for long-running tasks or memory leaks
4. Check for excessive DOM updates or reflows

#### Application State Debugging

**Vue DevTools**:
- Install Vue DevTools browser extension
- Inspect component state and props
- Monitor Pinia store state changes
- Track component re-renders and updates

**API State Debugging**:
```typescript
// Check current API state
console.log(useApiStore().state)

// Monitor WebSocket state
console.log(useWebSocketStore().connectionState)
```

### Error Recovery

#### Automatic Recovery

**Connection Recovery**:
- WebSocket automatically reconnects on connection loss
- API requests automatically retry on network failures
- Form state is preserved during temporary disconnections

**State Recovery**:
- Application state is persisted in localStorage
- Form data is automatically saved as user types
- Operation progress is maintained across page refreshes

#### Manual Recovery

**Clear Application State**:
```javascript
// Clear all stored application state
localStorage.clear()
sessionStorage.clear()

// Clear specific state
localStorage.removeItem('shelly-manager-state')
```

**Reset to Default Configuration**:
1. Navigate to Settings
2. Click "Reset to Defaults"
3. Confirm reset operation
4. Refresh page to apply changes

### Getting Help

#### Documentation Resources
- **User Guide**: This comprehensive UI guide
- **API Documentation**: Complete API reference
- **Video Tutorials**: Step-by-step video guides

#### Support Channels
- **GitHub Issues**: Report bugs and feature requests
- **Community Forum**: Community support and discussions
- **Documentation Wiki**: Community-maintained documentation
- **Developer Chat**: Real-time developer support

#### Reporting Issues

When reporting UI issues, please include:
1. **Browser Information**: Browser type, version, and platform
2. **Steps to Reproduce**: Detailed steps to reproduce the issue
3. **Expected Behavior**: What should happen
4. **Actual Behavior**: What actually happens
5. **Console Logs**: Any error messages from browser console
6. **Screenshots**: Visual evidence of the issue
7. **Configuration**: Relevant configuration settings

---

**Documentation Version**: 1.0  
**Last Updated**: 2024-01-15  
**Compatible Versions**: Shelly Manager UI v0.5.4+  
**Framework**: Vue.js 3 + TypeScript + Vite