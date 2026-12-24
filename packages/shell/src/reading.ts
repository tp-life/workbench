/*
 * "@workbench/shell/reading": pieces of reading views (articles, saved snapshots, books) shared by
 * modules. A separate entry so a distribution's main bundle does not carry them; import from here
 * in lazily loaded code.
 */
export { AICompanionPanel, type AICompanionPanelProps } from './AICompanionPanel'
