import { Column, Settings } from "./types"
import { transform } from "sucrase"

// The layout's handlers are TypeScript snippets the browser compiles itself:
// sucrase strips the types (about 200 KB of JavaScript — the TypeScript
// compiler would work too, but it is a few megabytes and the whole bundle used
// to be mostly it). ES features stay as written: the handlers run in the
// browser that fetched them.
const transpileHandler = (code: string | undefined): string =>
    transform(`` + (code ?? ""), { transforms: ["typescript"], disableESTransforms: true }).code

export class Layout {
    id?: string;
    name: string;
    columns: Column[] = [];
    /** The optional per-line parser for plain-text sources: one JS function
     *  that turns a raw line into the fields the columns read. */
    parser?: { tsCode: string };

    settings: Settings;

    constructor(name: string, settings: Settings) {
        this.name = name
        this.settings = settings;
    }

    loadFromObj(obj: any) {
        this.name = obj.name
        this.settings = obj.settings
        this.parser = obj.parser && obj.parser.tsCode ? { tsCode: obj.parser.tsCode } : undefined
        this.columns = obj.columns.map((c: Column) => {
            return this.prepareColumn(c)
        })
        this.processMiddlewareHandlers()
    }

    toObj(): object {
        return {
            name: this.name, columns: this.columns, settings: this.settings,
            ...(this.parser ? { parser: this.parser } : {}),
        }
    }

    removeColumn(id: string) {
        this.columns.splice(this.columns.findIndex(c => c.id === id), 1)
    }

    private prepareColumn(col: Column): Column {
        // a declarative column (from + type) needs no JavaScript: the browser
        // extracts it in runColumnHandler, the process renders it. Compiling an
        // empty handler here used to throw on every save that carried one.
        if (!col.handlerTsCode) {
            return col
        }

        let transpiled = transpileHandler(col.handlerTsCode)

        let code = `
        return function(line){
        try{
            let fn = ${transpiled}
            let out = fn(line)
            if(typeof out.text != 'string'){
                // make sure text is string
                out.text = JSON.stringify(out.text)
            }
            return out
        }catch(e){
            return {error: "Error: "+e.message}    
        }
    }`
        col.handler = new Function(code)() as any

        return col
    }

    processMiddlewareHandlers() {
        this.settings.middlewares = this.settings.middlewares.map(m => {
            let transpiled = transpileHandler(m.handlerTsCode)

            let code = `
                return function(line){
                try{
                    let fn = ${transpiled}
                    return fn(line)
                }catch(e){
                    console.error("Error while executing middleware '${m.name}': ", e.message)
                    return line    
                }
            }`

            m.handler = new Function(code)() as any
            return m
        })
    }

    private swapElement(indexA: number, indexB: number) {
        var tmp = this.columns[indexA];
        this.columns[indexA] = this.columns[indexB];
        this.columns[indexB] = tmp;
    }

    move(colId: string, diff: number) {
        let idx = this.columns.findIndex(c => c.id === colId)
        let idx2 = diff > 0 ? idx + 1 : idx - 1;
        this.swapElement(idx, idx2)
    }

    add(col: Column) {
        col.idx = this.columns.length === 0 ? 0 : this.columns.length
        col.id = Math.random().toString().substring(2, 8)
        col.width = col.width || 150

        if (col.handlerTsCode) {
            col = this.prepareColumn(col)
        }
        this.columns.push(col)
    }

    update(col: Column) {
        col = this.prepareColumn(col)
        let idx = this.columns.findIndex(c => c.id === col.id)
        this.columns[idx] = col
    }

    getColumn(id: string): Column {
        return this.columns.find(c => c.id === id)!
    }
}