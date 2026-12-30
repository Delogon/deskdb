// The texts of suggestions (relationships, field types, automations). A
// catalogue of its own that is loaded with them, because the main catalogues
// are part of the first load (docs/TRANSLATING.md). The German one (de.ts) is
// typed by this one, so a missing key fails the type check.
export const en = {
  // M8-P17

  // M8-P18

  // M8-P19
  autoFollowUp: 'When {trigger} becomes {value}, set {field} to {set}',
  autoFollowUpCheck: 'When {trigger} is {value}, set {field} to {set}',
  autoDefault: 'Give new records {set} in {field}',
  autoReminder: 'Remind about records past {date} that are not finished',
  autoForm: 'Notify the people who follow up on form submissions',
  autoSetToday: "today's date",
  autoSetNow: 'the current time',
  autoSetActor: 'the person who made the change',
  autoSetCreator: 'the person who created the record',
  autoSetChecked: 'checked',
  autoSetUnchecked: 'unchecked',
  autoSetMember: 'a particular member',
  autoCases: '{cases} of {total} times in the last {days} days.',
  autoCasesDefault: '{cases} of {total} new records in the last {days} days.',
  autoCasesReminder:
    '{cases} of {total} records whose date passed in the last {days} days were not finished by then.',
  autoCasesForm:
    '{cases} of {total} submissions in the last {days} days were edited within an hour by the same {people} people.',
  autoPreview: 'Preview',
  autoPreviewCount: 'It would have run {count} times in the last 30 days.',
  autoPreviewRecipients: 'Names: {names}',
  autoPreviewNoLabel: 'Record without a name',
  autoCreate: 'Create automation (off)',
  autoApplyDefault: 'Set default value',
  autoApplied: 'The default value is set.',
  autoUndo: 'Undo',
  autoDismiss: 'Dismiss',
  autoDueNote:
    'Runs once for each record past its date that meets the conditions, at most 500 each time.',
}

export type SuggestionMessages = typeof en
