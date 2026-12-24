
export type ConnectionStatus = "connected" | "not connected"

export type Settings = {
    maxMessages: number,
    entriesOrder: "asc" | "desc",
    leftColWidth: number,
    drawerColWidth: number,
    middlewares: Middleware[],
    correlationIdField?: string,
    paintCorrelationIdCell?: boolean,
    /** Paint the whole row, not just the correlation cell (issue #89). */
    paintCorrelationRow?: boolean,
}

export type Message = {
    /**
     * A random identifier for a message
     */
    id: string,
    /**
     * Monotonic sequence number assigned by the Logdy process when the message
     * entered its buffer. It is the cursor the UI pages with, and like the
     * backend's seq it never repeats and never goes backwards.
     */
    seq?: number,
    /**
     * Whether a log was produced as STDOUT (=1) or STDERR (=2)
     */
    log_type: number,
    /**
     * Raw content of the log line
     */
    content: string,
    /**
     * If the content is in json format, 
     * this field will be automatically populated with the parsed value
     */
    json_content?: any,
    /**
     * Specifies whether the 'content' field is in json format
     */
    is_json: boolean,
    /**
     * A UNIX timestamp in milliseconds for when the message was received by Logdy
     */
    ts: number,
    /**
     * A numerical key by which all of the messages will be ordered. Setting this key is useful
     * when you're dealing with multiple sources of logs and want them ordered, 
     * for example by the timestamp, then you can assign the timestamp value as this key.
     */
    order_key?: number,
    /**
     * Column values rendered by the Logdy process, keyed by column id. When a
     * message carries them the UI renders these instead of running the column
     * handlers itself, so there is one implementation of the layout.
     */
    columns?: { [columnId: string]: CellHandlerWithError },
    /**
     * Specifies the origin of the message
     */
    origin?: {
        /**
         * Origin port number
         */
        port?: string
        /**
         * Origin file name with path
         */
        file?: string,
        /**
         * Origin of the message coming from the API
         */
        api_source?: string,
        /**
         * Docker container name and id, when Logdy follows container logs
         */
        container?: string,
        container_id?: string,
        /**
         * Native log-source labels (`logdy service`): which source produced
         * the record (nginx, pm2, …), which service within it, which systemd
         * unit, and the derived severity.
         */
        source?: string,
        service?: string,
        unit?: string,
        level?: string
    },
    /** 
     * Special styles that will be applied to entire row
     * of the table. For example { "background": "red" }, will make the whole row
     * background red.
     */
    style?: object,
    /**
     * A correlation identifier used to trace log messages that belongs to the same transaction 
     * (chain of requests between components within a system).
     */
    correlation_id?: string,
    /**
     * This object can be filled with values that represent timings 
     * of the event represented by the particular log line.
     * All of the value must be positive numbers. 
     * There is no defined unit.
     */
    timing?: {
        /**
         * Represents a start of the event
         */
        start: number,
        /**
         * Represents an end of the event
         */
        end?: number,
        /**
         * Represents a duration of the event. In case an 'end' is present
         * this field will be ignored.
         */
        duration?: number,
        /**
         * The message to present when hovering over block in trace view
         */
        label?: string,
        /**
         * Styles to be applied to a particular trace
         */
        style?: {
            /**
             * Background style
             */
            backgroundColor?: string,
            /**
             * Border style
             */
            border?: string,
            /**
             * Font color
             */
            color?: string,
        }
    }
}

export type CellHandler = {
    /**
     * The value that will be presented in the table cell or log drawer
     */
    text?: string,
    /**
     * Whether the value is in JSON format
     * if so, a better formatting will be applied in the Log drawer
     */
    isJson?: boolean,
    /** 
     * Special styles that will be applied to a particular cell
     * in the table. For example { "background": "red" }, will make the cell
     * background red.
     */
    style?: object,
    /**
     * A list of Facets that for a particular line
     */
    facets?: Facet[],
    /**
     * Whether 'text' is allowed to contain HTML tags.
     * Setting it to 'true' is danger since the string will be interpreted as HTML
     * and opens a vulnerability for XSS attacks.
     */
    allowHtmlInText?: boolean
}

export type Facet = {
    /**
     * A facet name, will be used to group values under same label
     */
    name: string,
    /**
     * A facet value, will be used to automatically build filters
     */
    value: string
}

type RowHandlerFn = (line: Message) => Message | void

export type CellHandlerWithError = CellHandler & { error?: string }

type CellHandlerFn = (line: Message) => CellHandlerWithError

export type Middleware = {
    id: string,
    name: string,
    handler?: RowHandlerFn,
    handlerTsCode?: string,
}

export type FacetItem = {
    count: number,
    /** the value sent with a selection (and matched by the backend) */
    label: string,
    /** what the row shows when the value is not its own label (origins) */
    display?: string,
    selected: boolean
}
export type FacetCollection = {
    items: FacetItem[],
    toggled: boolean,
    name: string
}
export type FacetValues = Record<string, FacetCollection>

export type Column = {
    id: string
    name: string,
    idx?: number,
    /** Column width in px, or "max": fill the width the other columns leave. */
    width?: number | "max"
    hidden?: boolean
    handler?: CellHandlerFn,
    /** Declarative extraction: a dotted path into the record's JSON. */
    from?: string,
    /** What the extractor renders: string | number | bool | timestamp. */
    type?: string,
    /** Go layout for timestamp columns whose shape detection cannot guess. */
    dateFormat?: string,
handlerTsCode?: string,
    faceted?: boolean,
    /**
     * The origins (labels of the origins facet, e.g. "origin_source_nginx" or
     * "origin_source_files|access.log") this column belongs to. A column with
     * origins shows only while one of them is selected; without it, always.
     */
    origins?: string[],
}

export type MessageMetadata = {
    opened?: boolean,
    starred?: boolean
}

export type StoredMessage = MessageMetadata & {
    id?: string,
    message: Message
}

export type TraceRow = {
    id: string,
    offset: number,
    width: number,
    label?: string,
    style?: object,
}

export type Row = MessageMetadata & {
    id: string,
    open?: boolean,
    orderKey?: number,
    msg: Message,
    cells: CellHandlerWithError[], // these are the columns in the table
    fields: CellHandlerWithError[], // these are the fields visible only in the drawer
    facets: Facet[] // these are facets cumulated from all cells
}
/**
 * A container as the Logdy process lists it from the Docker daemon.
 */
export type DockerContainer = {
    id: string,
    name: string,
    image: string,
    state: string,
    /** Docker's human readable state, e.g. "Up 6 days" */
    status: string,
    created: number,
}

/**
 * One container log stream the Logdy process is following.
 */
export type DockerAttachment = {
    id: string,
    name: string,
    image: string,
    state: string,
    follow: boolean,
    tail: number,
    started_at: string,
    ended_at?: string,
    /** how many lines this stream produced into the buffer */
    messages: number,
    error?: string,
    streaming: boolean,
}

export type DockerAttachResult = {
    attached: DockerAttachment[],
    failed: { ref: string, error: string }[],
}

/**
 * One detection probe of a native log source (`logdy service`).
 */
export type SourceProbeHit = {
    kind: string,
    target: string,
    found: boolean,
    readable: boolean,
    hint?: string,
    error?: string,
}

/**
 * One concrete thing a source can load: a log file on disk, a systemd unit in
 * the journal. The panel lists them so loading is a checkbox choice instead of
 * an all-or-nothing attach.
 */
export type SourceItem = {
    /** what attach takes: the full path for files, the unit name for units */
    id: string,
    kind: string, // "file" | "unit"
    /** the short name the panel shows */
    label: string,
    /**
     * Size in bytes and the file dates (unix millis); 0 or absent when
     * unknown — units carry none. They let the picker show what loading
     * means before it happens: a 4 GB log is a different choice than a 12 KB
     * one.
     */
    size?: number,
    created?: number,
    modified?: number,
}

/**
 * A log source as the Logdy process detects it on this host.
 */
export type SourceDetection = {
    source: string,
    description: string,
    tier?: string,
    /** reader type: tail, journal, exec, stream or push */
    read_type: string,
    matched: boolean,
    readable: boolean,
    hint?: string,
    hits: SourceProbeHit[],
    /** log paths the source would read (resolved from its config) */
    candidates: string[],
    /** the concrete things to load: files on disk, systemd units */
    items: SourceItem[],
}

/**
 * One log source the Logdy process is reading (`logdy service`).
 */
export type SourceAttachment = {
    source: string,
    description: string,
    /** reader type: tail, journal, exec, stream or push */
    read_type: string,
    paths?: string[],
    /** the loaded item ids (files/units); empty means the whole source */
    items?: string[],
    started_at: string,
    /** how many lines this source produced into the buffer */
    /** how many lines the loaded files hold in all (0 = unknown) */
    total_lines?: number,
    /** false for a snapshot load ("load" without "and tail") */
    follow?: boolean,
    /** true when a snapshot load has finished reading */
    done?: boolean,
    lines: number,
}

export type SourceAttachResult = {
    /** one entry per asked-for source; a bad name fails alone, not the request */
    results: { source: string, attached?: SourceAttachment, error?: string }[],
    attachments: SourceAttachment[],
}
