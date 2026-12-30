// The blocks that show records, as one module. They share their components
// with the table's page; one module keeps those in one chunk there, which
// compresses much better than one chunk for each block's share.
export { default as board } from './BoardBlock'
export { default as gallery } from './GalleryBlock'
export { default as list } from './ListBlock'
export { default as record } from './RecordBlock'
export { default as view } from './ViewBlock'
