import type {AnnounceCopy, AnnounceView, Announcement} from './announceLogic';
import {PLUGIN_BASE} from './manifest';

// The Announcements card's requests (server/announce_api.go), for system
// admins only. Kept apart from client.ts, which the lab replaces whole.

export type AnnounceList = {on: boolean; zone: string; ntfy?: boolean; announcements: AnnounceView[]};
export type AnnounceSaved = {announcement: AnnounceView; warnings: string[]; edited?: number};
export type AnnounceChannel = {id: string; name: string; private?: boolean};

function headers(json: boolean): Record<string, string> {
    const sent: Record<string, string> = {'X-Requested-With': 'XMLHttpRequest'};
    const match = document.cookie.match(/(?:^|;\s*)MMCSRF=([^;]+)/);
    if (match) {
        sent['X-CSRF-Token'] = decodeURIComponent(match[1]);
    }
    if (json) {
        sent['Content-Type'] = 'application/json';
    }

    return sent;
}

// The server's own sentence for a refusal, or a plain one when it sent none.
async function request<T>(path: string, method = 'GET', body?: unknown, raw?: Blob): Promise<T> {
    const response = await fetch(PLUGIN_BASE + path, {
        method,
        credentials: 'same-origin',
        headers: headers(raw === undefined && body !== undefined),
        body: raw ?? (body === undefined ? undefined : JSON.stringify(body)),
    });

    if (!response.ok) {
        let words = '';
        try {
            const answer = await response.json();
            words = answer && typeof answer.error === 'string' ? answer.error : '';
        } catch {
            // Not the plugin's answer.
        }
        throw new Error(words || `Request failed (${response.status})`);
    }

    return response.json() as Promise<T>;
}

const ROOT = '/api/v1/admin/announcements';

export const fetchAnnouncements = (): Promise<AnnounceList> => request<AnnounceList>(ROOT);

export const saveAnnouncement = (announcement: Announcement, editLast = false): Promise<AnnounceSaved> =>
    request<AnnounceSaved>(ROOT, announcement.id ? 'PUT' : 'POST', {announcement, editLast});

export const deleteAnnouncement = (id: string): Promise<{ok: boolean}> =>
    request<{ok: boolean}>(`${ROOT}?id=${encodeURIComponent(id)}`, 'DELETE');

export const pauseAnnouncement = (id: string, paused: boolean): Promise<AnnounceSaved> =>
    request<AnnounceSaved>(`${ROOT}/pause`, 'POST', {id, paused});

export const testAnnouncement = (announcement: Announcement): Promise<{ok: boolean; warnings: string[]}> =>
    request<{ok: boolean; warnings: string[]}>(`${ROOT}/test`, 'POST', {announcement});

export const postAnnouncementNow = (id: string): Promise<{copies: AnnounceCopy[]}> =>
    request<{copies: AnnounceCopy[]}>(`${ROOT}/now`, 'POST', {id});

export const fetchAnnouncementHistory = (id: string): Promise<{copies: AnnounceCopy[]; channelNames: Record<string, string>}> =>
    request<{copies: AnnounceCopy[]; channelNames: Record<string, string>}>(`${ROOT}/history?id=${encodeURIComponent(id)}`);

export const uploadAnnouncementImage = (picture: Blob): Promise<{url: string}> =>
    request<{url: string}>(`${ROOT}/image`, 'POST', undefined, picture);

export const searchAnnouncementChannels = (query: string): Promise<{channels: AnnounceChannel[]; note?: string}> =>
    request<{channels: AnnounceChannel[]; note?: string}>(`${ROOT}/channels?q=${encodeURIComponent(query)}`);
