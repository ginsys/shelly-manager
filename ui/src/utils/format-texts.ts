// What each export format is for, and whether Shelly Manager can put it back. Shown under the choice.
const texts: Record<string, string> = {
  backup: 'A copy of the data of Shelly Manager, passwords included. Shelly Manager can put it back, from Backup Management.',
  json: 'Devices, templates and, if chosen, discovered devices in one JSON file, for your own scripts and tools. Shelly Manager cannot import it.',
  yaml: 'Devices, templates and, if chosen, discovered devices in one YAML file, for your own scripts and tools. Shelly Manager cannot import it.',
  sma: 'An archive of devices, templates and, if chosen, discovered devices, with integrity data. Passwords are left out unless you choose to keep them. Shelly Manager can import it, through its API only.',
  gitops: 'Device configurations as YAML files in folders, to keep in Git. Shelly Manager cannot import them.',
  opnsense: 'For an OPNsense router: a firewall alias with the addresses of the devices. It may not work with a current OPNsense version. Shelly Manager cannot import from it.',
}

/** The text of a format; a format this file does not know shows what the server says about it. */
export const formatText = (name: string, fallback = ''): string => (Object.hasOwn(texts, name) ? texts[name] : fallback)
