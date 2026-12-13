// A test double for monaco-editor: the settings tests cover behaviour, not
// the code editor's rendering.
const model = {
    setValue: () => { },
    getValue: () => "",
    getLineCount: () => 1,
    uri: { toString: () => "ts:new.ts" },
}

export const MarkerSeverity = { Error: 8 }
export const Uri = { parse: (s: string) => ({ toString: () => s }) }
export const languages = {
    typescript: {
        ScriptTarget: { ES2015: 2, ES2020: 7 },
        ModuleKind: { ESNext: 99 },
        typescriptDefaults: {
            setCompilerOptions: () => { },
            setDiagnosticsOptions: () => { },
            addExtraLib: () => ({ dispose: () => { } }),
        },
    },
}
export const editor = {
    createModel: () => model,
    create: () => ({ setModel: () => { }, layout: () => { }, updateOptions: () => { } }),
    getModel: () => null,
    getModelMarkers: () => [],
    getModels: () => [model],
}

export default { MarkerSeverity, Uri, languages, editor }
