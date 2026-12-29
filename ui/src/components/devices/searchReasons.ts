import type { SearchProblemReason } from '../../api/discovery'

// Why the settings of a device could not be read, in the words that the search result and the page
// of one device share. What to do about it differs per page and is added there.
export const reasons: Record<SearchProblemReason, string> = {
  login_needed: 'a login is needed',
  login_refused: 'the login was refused',
  stored_login_refused: 'the saved login was refused',
  no_answer: 'no answer',
  read_failed: 'could not be read',
  not_saved: 'could not be saved. See the server log.',
  no_address: 'the address is not known',
}
