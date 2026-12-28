import { useMainStore } from "../store";

/**
 * The read-API fetch the widgets use: the same credential the table's own
 * reads carry (the UI password as `password`), the same JSON errors.
 */
export const copilotFetchJSON = async (path: string, params: Record<string, any> = {}): Promise<any> => {
    const url = new URL("api/" + path, window.location.href);
    const password = useMainStore().getPassword();
    if (password) url.searchParams.set("password", password);
    for (const [key, value] of Object.entries(params)) {
        if (value === undefined || value === null || value === "" || value === false) continue;
        if (Array.isArray(value)) {
            for (const item of value) url.searchParams.append(key, String(item));
        } else {
            url.searchParams.set(key, String(value));
        }
    }

    const res = await fetch(url.toString());
    if (!res.ok) {
        const text = await res.text().catch(() => "");
        let message = text;
        try {
            const parsed = JSON.parse(text) as { error?: string };
            if (parsed && typeof parsed.error === "string" && parsed.error) message = parsed.error;
        } catch {
            // not JSON: keep the raw body
        }
        throw new Error(message || `The API answered ${res.status}`);
    }
    return res.json();
};
