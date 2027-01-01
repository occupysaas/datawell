<script setup lang="ts">
import { autocompletion, completionKeymap, type CompletionSource } from '@codemirror/autocomplete'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { python } from '@codemirror/lang-python'
import { sql } from '@codemirror/lang-sql'
import { bracketMatching, HighlightStyle, indentOnInput, indentUnit, StreamLanguage, syntaxHighlighting } from '@codemirror/language'
import { scala } from '@codemirror/legacy-modes/mode/clike'
import { r } from '@codemirror/legacy-modes/mode/r'
import { shell } from '@codemirror/legacy-modes/mode/shell'
import { Compartment, EditorState } from '@codemirror/state'
import { drawSelection, EditorView, keymap } from '@codemirror/view'
import { tags } from '@lezer/highlight'
import { onBeforeUnmount, onMounted, useTemplateRef, watch } from 'vue'

// Code with colors, for one cell. Tab moves on to the next control, as it does
// everywhere else. With `runs`, Ctrl+Enter or Cmd+Enter asks to run it.
// With `names`, it suggests those and the words of the language: Enter takes one.
const props = defineProps<{ label: string; language: string; readonly?: boolean; runs?: boolean; names?: CompletionSource }>()
const emit = defineEmits<{ run: [] }>()
const model = defineModel<string>({ required: true })
const host = useTemplateRef<HTMLElement>('host')
let view: EditorView | undefined

const languages: Record<string, () => ReturnType<typeof python> | StreamLanguage<unknown>> = {
  PYTHON: python, SQL: () => sql(), SCALA: () => StreamLanguage.define(scala), R: () => StreamLanguage.define(r), SHELL: () => StreamLanguage.define(shell),
}
const [language, attributes] = [new Compartment(), new Compartment()]
const colors = HighlightStyle.define([
  { tag: [tags.keyword, tags.operatorKeyword, tags.modifier, tags.controlKeyword], color: 'var(--accent)', fontWeight: 'bold' },
  { tag: [tags.string, tags.special(tags.string)], color: 'var(--selected-ink)' },
  { tag: [tags.number, tags.bool, tags.null], color: 'var(--focus)' },
  { tag: tags.comment, color: 'var(--muted)', fontStyle: 'italic' },
  { tag: [tags.function(tags.variableName), tags.function(tags.propertyName), tags.typeName, tags.className], fontWeight: 'bold' },
])
const look = EditorView.theme({
  '&': { color: 'var(--ink)', backgroundColor: 'transparent', fontSize: '0.875rem' },
  '&.cm-focused': { outline: '3px solid var(--focus)', outlineOffset: '2px' },
  '.cm-scroller': { fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace', lineHeight: '1.6' },
  '.cm-content': { minHeight: 'var(--least, auto)', padding: '0.75rem 0', caretColor: 'var(--ink)' },
  '.cm-line': { padding: '0 0.75rem' },
  '.cm-cursor': { borderLeftColor: 'var(--ink)' },
  '.cm-selectionBackground, &.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground': { backgroundColor: 'var(--hair)' },
  '.cm-tooltip': { color: 'var(--ink)', backgroundColor: 'var(--bg)', border: '1px solid var(--rule)', borderRadius: '0.25rem' },
  '.cm-tooltip.cm-tooltip-autocomplete > ul': { fontFamily: 'inherit', maxWidth: 'min(24rem, 90vw)' },
  '.cm-tooltip.cm-tooltip-autocomplete > ul > li': { padding: '0.375rem 0.75rem' },
  '.cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]': { color: 'var(--selected-ink)', backgroundColor: 'var(--selected)' },
  '.cm-completionMatchedText': { textDecoration: 'none', fontWeight: 'bold' },
  '&.cm-focused .cm-matchingBracket': { backgroundColor: 'var(--selected)' },
})
/** Before the other keys, so that Enter and the arrows work in the list. */
const suggesting = () => (props.names ? [autocompletion({ icons: false }), EditorState.languageData.of(() => [{ autocomplete: props.names }]), keymap.of(completionKeymap)] : [])
const support = () => languages[props.language]?.() ?? []
const about = () => EditorView.contentAttributes.of({ 'aria-label': props.label, 'aria-readonly': String(!!props.readonly), spellcheck: 'false' })

onMounted(() => {
  // The server's Content-Security-Policy refuses style elements. Inside a shadow
  // root the editor uses adopted style sheets, which it allows.
  const root = host.value!.attachShadow({ mode: 'open' })
  view = new EditorView({
    root,
    parent: root,
    state: EditorState.create({
      doc: model.value,
      extensions: [
        history(), drawSelection(), indentOnInput(), bracketMatching(), indentUnit.of('    '), EditorView.lineWrapping,
        keymap.of([{ key: 'Mod-Enter', run: () => { if (props.runs) emit('run'); return !!props.runs } }]),
        suggesting(),
        keymap.of([...defaultKeymap, ...historyKeymap]), syntaxHighlighting(colors), look,
        language.of(support()), attributes.of(about()), EditorState.readOnly.of(!!props.readonly),
        EditorView.updateListener.of((update) => { if (update.docChanged) model.value = update.state.doc.toString() }),
      ],
    }),
  })
})
watch(() => props.language, () => view?.dispatch({ effects: language.reconfigure(support()) }))
watch(() => props.label, () => view?.dispatch({ effects: attributes.reconfigure(about()) }))
watch(model, (text) => {
  if (view && text !== view.state.doc.toString()) view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } })
})
onBeforeUnmount(() => view?.destroy())
defineExpose({ focus: () => view?.focus() })
</script>

<template><div ref="host" dir="ltr" class="min-w-0" /></template>
