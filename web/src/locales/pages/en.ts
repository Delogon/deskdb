// The texts of pages: the blocks and the editor. A catalogue of its own that is
// loaded with a page, because the main catalogues are part of the first load
// (docs/TRANSLATING.md). The German one (de.ts) is typed by this one, so a
// missing key fails the type check.
export const en = {
  // M8-P03
  pageNotAvailable: 'Not available to you',
  pageGone: 'This page does not exist or is not available to you.',
  pageToBase: 'Back to the base',
  pageEmpty: 'This page has no blocks yet.',
  pageBlockBroken: 'This block could not be shown.',
  pageBlockUnknown: 'This kind of block is not available in this version.',
  pageBlockTimeout: 'This block took too long to load.',
  pageBlockRetry: 'Try again',
  pageDrift: 'This block needs attention',
  pageBlockHeading: 'Heading',
  pageBlockText: 'Text',
  pageBlockLinks: 'Links',
  pageBlockGeneric: 'Block',

  // M8-P06

  // M8-P07

  // M8-P08

  // M8-P09

  // M8-N02

  // M8-P11

  // M8-P12

  // M8-P13
}

export type PageMessages = typeof en
