import React from 'react';

import {setStreamChatOn} from '../client';
import {wantEmojiIn} from '../emoji';
import {inTextField} from '../focusGuard';
import {isPasteKey} from '../focusTrap';
import {openHashtag} from '../hashtagOpen';
import {useIdentity} from '../identity';
import {composing} from '../keys';
import {currentChannelId, currentUserId, displayNameOf, profileOf, sendsOnCtrlEnter} from '../mattermost';
import {
    changeAlone, changeOf, chatPanelShown, chatStreams, chatTrouble, deleteInChat, draftFor, draftIsOld, draftOf,
    editInChat, endChange, isChanging, isUnsure, keepChange, keepDraft, openedInChat, reactInChat, sayInChat,
    settleWaiting, useStreamChat, wasDeleted,
} from '../streamChat';
import {CHAT_MOST, chatHandle, follows, isGone, reactedOf, reactedWords, tooLong} from '../streamChatLogic';
import type {Chat, Waiting} from '../streamChatLogic';
import {clockTime, dateOf, pastDay, postedAt, viewerZone} from '../time';
import {useTwoClicks} from '../twoClicks';
import type {ChatPost, SoundEmoji, Stream} from '../types';
import {useNameColor} from '../useLooks';

import {Avatar} from './Avatar';
import {EmojiChooser} from './EmojiChooser';
import {BinIcon, ChevronIcon, CloseIcon, PencilIcon, SmileIcon} from './icons';

// The chat of the stream being watched, under the picture (contract/README.md,
// "Chatting with a stream"; the apps show the same one). It is no channel of
// Mattermost's as far as anybody can see, so it is drawn here, with
// Mattermost's own Markdown, emoji, mentions and, for writing, its own text
// box with the suggestions people know. Everything of it is gone when the
// stream is over, or each message a day after it was sent where the stream
// never is.

const HIDDEN_KEY = 'matty-stream-chat-hidden';

// How near the end still counts as the end.
const NEAR = 24;

type PostUtils = {
    formatText?: (text: string, options?: Record<string, unknown>) => string;
    messageHtmlToComponent?: (html: string, options?: Record<string, unknown>) => React.ReactNode;
};

type Textbox = React.ComponentType<Record<string, unknown>>;

// What Mattermost puts on the page for plugins. Public but untyped, so each is
// looked for before it is used.
const page = (): {PostUtils?: PostUtils; Components?: {Textbox?: Textbox}} => window as never;

function wasHidden(): boolean {
    try {
        return window.localStorage.getItem(HIDDEN_KEY) === '1';
    } catch {
        return false;
    }
}

function rememberHidden(hidden: boolean): void {
    try {
        if (hidden) {
            window.localStorage.setItem(HIDDEN_KEY, '1');
        } else {
            window.localStorage.removeItem(HIDDEN_KEY);
        }
    } catch {
        // Not remembered, then.
    }
}

const nameOf = (post: {user_id: string; who?: string}): string => {
    const profile = profileOf(post.user_id);

    return profile ? displayNameOf(profile) : post.who || 'Someone';
};

// What is still words after Mattermost drew it, and looks like an emoji of the
// server's own, is asked for. An emoji that is drawn has its name in it too.
function useDrawnEmoji(of: React.DependencyList): React.RefObject<HTMLDivElement | null> {
    const box = React.useRef<HTMLDivElement | null>(null);
    React.useEffect(() => {
        const words: string[] = [];
        const walker = box.current ? document.createTreeWalker(box.current, NodeFilter.SHOW_TEXT) : null;
        while (walker?.nextNode()) {
            const {nodeValue, parentElement} = walker.currentNode;
            if (nodeValue?.includes(':') && !parentElement?.closest('.emoticon, code, pre, a')) {
                words.push(nodeValue);
            }
        }
        wantEmojiIn(words);
    }, of); // eslint-disable-line react-hooks/exhaustive-deps

    return box;
}

// A message's words as Mattermost draws them in a channel, or as they were
// written where it has nothing to draw them with.
const Words: React.FC<{text: string; username: string}> = ({text, username}) => {
    const box = useDrawnEmoji([text]);
    const drawn = React.useMemo(() => {
        const utils = page().PostUtils;
        try {
            const html = utils?.formatText?.(text, {
                markdown: true, atMentions: true, mentionHighlight: true, mentionKeys: [{key: `@${username}`}], singleline: false,
            });

            return html === undefined ? null : utils?.messageHtmlToComponent?.(html, {mentions: true, emoji: true, images: true, fetchMissingUsers: true}) ?? null;
        } catch {
            return null;
        }
    }, [text, username]);

    return (
        <div
            ref={box}
            className='vntv-chat-words post-message__text'
            data-plain={drawn === null ? 'true' : undefined}
            onClick={(event) => {
                // A hashtag of Mattermost's is a link to nowhere that the
                // channel view acts on; here the panel's own search does.
                const tag = (event.target as HTMLElement).closest<HTMLElement>('[data-hashtag]')?.dataset.hashtag;
                if (tag) {
                    event.preventDefault();
                    openHashtag(tag.replace(/^#/, ''));
                }
            }}
        >{drawn ?? text}</div>
    );
};

// One emoji by its name, the server's own ones included.
const NamedEmoji: React.FC<{name: string}> = ({name}) => {
    const drawn = React.useMemo(() => {
        try {
            return (/^[a-zA-Z0-9_+-]+$/).test(name) ?
                page().PostUtils?.messageHtmlToComponent?.(`<span data-emoticon="${name}">:${name}:</span>`, {emoji: true}) ?? null : null;
        } catch {
            return null;
        }
    }, [name]);

    const box = useDrawnEmoji([name]);

    return (
        <span
            ref={box}
            className='vntv-chat-emoji'
        >{drawn ?? `:${name}:`}</span>
    );
};

type MessageProps = {
    post: ChatPost;
    joined: boolean;
    me: {id: string; username: string};
    moderate: boolean;
    onEdit: (post: ChatPost) => void;
    onReact: (post: ChatPost) => void;
    onDelete: (post: ChatPost) => void;
    onTrouble: (words: string) => void;
};

const Message: React.FC<MessageProps> = ({post, joined, me, moderate, onEdit, onReact, onDelete, onTrouble}) => {
    const color = useNameColor(post.user_id);
    const twice = useTwoClicks();
    const mine = post.user_id === me.id;
    const zone = viewerZone();
    const name = nameOf(post);
    const reacted = reactedOf(post, me.id);
    const people = (ids: string[]) => reactedWords(ids.map((id) => (id === me.id ? 'You' : nameOf({user_id: id}))));
    const react = (emoji: string, on: boolean) => void reactInChat(post.id, emoji, on).catch((reason) => onTrouble(chatTrouble(reason)));

    return (
        <li
            className='vntv-chat-message'
            data-joined={joined ? 'true' : undefined}
        >
            {joined ? (
                <span
                    className='vntv-chat-when'
                    title={postedAt(post.create_at, zone)}
                    aria-hidden='true'
                >{clockTime(post.create_at, zone)}</span>
            ) : (
                <Avatar
                    userId={post.user_id}
                    name={name}
                    className='vntv-chat-face'
                    decorative={true}
                />
            )}
            <div className='vntv-chat-main'>
                {/* A screen reader has it above every message. So none is read out anew
                    when the one above, which had it for both, is deleted. */}
                <div className={joined ? 'vntv-chat-head vntv-sr-only' : 'vntv-chat-head'}>
                    <span
                        className='vntv-chat-name'
                        style={color ? {color} : undefined}
                        title={`@${post.username}`}
                    >{name}</span>
                    <span
                        className='vntv-chat-time'
                        title={postedAt(post.create_at, zone)}
                    >{clockTime(post.create_at, zone)}</span>
                </div>
                <Words
                    text={post.message}
                    username={me.username}
                />
                {post.edit_at > 0 ? <span className='vntv-chat-edited'>{'Edited'}</span> : null}
                {reacted.length > 0 ? (
                    <div className='vntv-chat-reactions'>
                        {reacted.map((one) => (
                            <button
                                key={one.name}
                                type='button'
                                className='vntv-chat-reaction'
                                aria-pressed={one.mine}
                                aria-label={`:${one.name}: ${people(one.people)}`}
                                title={`${people(one.people)} reacted with :${one.name}:`}
                                onClick={() => react(one.name, !one.mine)}
                            >
                                <NamedEmoji name={one.name}/>
                                <span>{one.people.length}</span>
                            </button>
                        ))}
                    </div>
                ) : null}
            </div>
            <span
                className='vntv-chat-tools'
                data-armed={twice.armed === 'delete' ? 'true' : undefined}
            >
                <button
                    type='button'
                    className='vntv-chat-tool'
                    aria-label={`React to ${name}’s message`}
                    title='Add a reaction'
                    onClick={() => onReact(post)}
                ><SmileIcon size={16}/></button>
                {mine ? (
                    <button
                        type='button'
                        className='vntv-chat-tool'
                        aria-label='Edit your message'
                        title='Edit'
                        onClick={() => onEdit(post)}
                    ><PencilIcon size={15}/></button>
                ) : null}
                {mine || moderate ? (
                    <button
                        type='button'
                        className='vntv-chat-tool vntv-chat-delete'
                        aria-label={twice.armed === 'delete' ? 'Click again to delete' : `Delete ${mine ? 'your' : `${name}’s`} message`}
                        title='Delete'
                        onClick={(event) => {
                            if (twice.press('delete', event)) {
                                onDelete(post);
                            }
                        }}
                    >{twice.armed === 'delete' ? 'Click again to delete' : <BinIcon size={15}/>}</button>
                ) : null}
            </span>
        </li>
    );
};

const OwnWaiting: React.FC<{one: Waiting; me: {id: string; username: string}; name: string}> = ({one, me, name}) => (
    <li
        className='vntv-chat-message'
        data-waiting={one.error === '' ? 'true' : undefined}
    >
        <Avatar
            userId={me.id}
            name={name}
            className='vntv-chat-face'
            decorative={true}
        />
        <div className='vntv-chat-main'>
            <div className='vntv-chat-head'><span className='vntv-chat-name'>{name}</span></div>
            <Words
                text={one.message}
                username={me.username}
            />
            {one.error === '' ? null : (
                <div
                    className='vntv-chat-refused'
                    role='alert'
                >
                    <span>{one.error}</span>
                    <button
                        type='button'
                        className='vntv-sheet-action'
                        onClick={() => settleWaiting(one.key, true)}
                    >{'Send again'}</button>
                    <button
                        type='button'
                        className='vntv-sheet-action'
                        onClick={() => settleWaiting(one.key, false)}
                    >{'Discard'}</button>
                </div>
            )}
        </div>
    </li>
);

// When what is written is deleted.
const goes = (lasts: number): string => (lasts > 0 ? `Messages are deleted after ${Math.round(lasts / 3600000)} hours.` : 'It’s deleted when the stream ends.');

// The day it is, for a page that is open when the next one begins.
const dayNow = (): string => dateOf(Date.now(), viewerZone());

function useToday(): string {
    const [today, setToday] = React.useState(dayNow);
    React.useEffect(() => {
        const timer = window.setInterval(() => setToday(dayNow()), 30000);

        return () => window.clearInterval(timer);
    }, []);

    return today;
}

// The day above each message that is the first of it, '' above the others. A chat of
// today says nothing of that.
const daysOf = (posts: ChatPost[]): string[] => {
    const zone = viewerZone();
    const now = Date.now();
    const days = posts.map((post) => pastDay(post.create_at, zone, now));

    return days.map((day, index) => (day === (index === 0 ? pastDay(now, zone, now) : days[index - 1]) ? '' : day));
};

// Mattermost's text box may one day want something this page does not give it.
// Then a plain one takes its place, and the chat stays usable.
class OrPlain extends React.Component<{plain: React.ReactNode; children: React.ReactNode}, {failed: boolean}> {
    public state = {failed: false};

    public static getDerivedStateFromError(): {failed: boolean} {
        return {failed: true};
    }

    public render(): React.ReactNode {
        return this.state.failed ? this.props.plain : this.props.children;
    }
}

const FIELD = 'vntv_stream_chat_textbox';

const fieldIn = (box: Element | null | undefined) => box?.querySelector<HTMLTextAreaElement>('.vntv-chat-field textarea') || null;

// A button that is pressed while somebody writes here leaves the cursor where it is.
const keepCursor = (event: React.MouseEvent) => {
    const at = document.activeElement;
    if (at?.closest('.vntv-chat') && inTextField(at) && (event.target as Element).closest('button')) {
        event.preventDefault();
    }
};

// Where somebody reads, writes and reacts: all of the box but its top.
const TALK = '.vntv-chat-view, .vntv-chat-foot, .vntv-chat-chooser';

// How long the box of a chat that is over waits for somebody whose last press or key
// was here, when there are no words in its field.
const PAUSE_MS = 15000;

// Two presses closer together than this are a double click, or a key that bounced.
const TWICE_MS = 500;

// Whether somebody is at the chat. Without the cursor in a text box Mattermost puts
// the next words into the one of the channel beside it, and Enter posts them there
// for good: after a message was clicked, when the button that was pressed went away,
// or when the chat did. So it goes by where the last press was, or the cursor went
// last. Words that are typed after that go into this box's field, whatever has the
// cursor by then. While words are waiting there, a press on another button of the
// panel does not count as leaving, unless the chat is over and they can't be sent.
function useAtChat(box: React.RefObject<HTMLElement | null>, over: React.RefObject<boolean>, onLeft: () => void): {stays: () => boolean; leave: () => void} {
    const at = React.useRef(false);
    const last = React.useRef(0);
    const left = React.useRef(onLeft);
    left.current = onLeft;

    React.useEffect(() => {
        let pressed = false;
        const went = ({target, type}: Event) => {
            if (!(target instanceof Element)) {
                return;
            }
            if (box.current?.contains(target)) {
                at.current = target.closest(TALK) !== null;
            } else if (inTextField(target) || !target.closest('.vntv-panel') || over.current || !fieldIn(box.current)?.value) {
                at.current = false;
            }
            last.current = Date.now();
            if (!at.current) {
                // After the press, so that what was pressed is still there for it.
                if (type === 'pointerdown') {
                    pressed = true;
                } else if (!pressed) {
                    window.setTimeout(() => left.current(), 0);
                }
            }
        };
        const released = () => {
            if (pressed) {
                pressed = false;
                window.setTimeout(() => left.current(), 0);
            }
        };

        // On the body, after the page's own buttons had the key and before
        // Mattermost has, which listens on the document.
        const typed = (event: KeyboardEvent) => {
            const target = event.target as Element;

            // A press can end where the page does not hear of it.
            released();
            if (!at.current && !box.current?.contains(target)) {
                return;
            }
            last.current = Date.now();

            // A browser that fills in a field sends keys without a name.
            const letter = event.key?.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey;
            if (
                event.defaultPrevented || inTextField(target) || !(letter || isPasteKey(event)) ||
                (event.key === ' ' && target.closest('button, a, summary, [role="button"], [role="switch"]'))
            ) {
                return;
            }
            const chooser = box.current?.querySelector('.vntv-chat-chooser');
            const field = chooser && (target === document.body || chooser.contains(target)) ? chooser.querySelector('input') : fieldIn(box.current);
            if (field) {
                field.focus({preventScroll: true});
            } else if (at.current) {
                event.stopPropagation();
            }
        };
        document.addEventListener('pointerdown', went, true);
        document.addEventListener('pointerup', released, true);
        document.addEventListener('pointercancel', released, true);
        document.addEventListener('focusin', went, true);
        document.body.addEventListener('keydown', typed);

        return () => {
            document.removeEventListener('pointerdown', went, true);
            document.removeEventListener('pointerup', released, true);
            document.removeEventListener('pointercancel', released, true);
            document.removeEventListener('focusin', went, true);
            document.body.removeEventListener('keydown', typed);
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    return {
        stays: () => {
            const active = document.activeElement;

            return Boolean(active && box.current?.contains(active) && active.closest('.vntv-chat-foot, .vntv-chat-chooser')) ||
                (at.current && (Boolean(fieldIn(box.current)?.value) || Date.now() - last.current < PAUSE_MS));
        },
        leave: () => {
            at.current = false;
        },
    };
}

type ComposerProps = {
    handle: string;

    // The chat has ended or was turned off. What is written goes nowhere.
    over: boolean;
    chat: Chat;
    me: {id: string; username: string};
    editing: ChatPost | null;
    onEdit: (post: ChatPost | null) => void;
    choosing: boolean;
    onChoose: () => void;
    insert: {text: string; n: number};
    trouble: string;
    onTrouble: (words: string) => void;

    // Whether words are waiting in the field.
    onWriting: (on: boolean) => void;
};

const Composer: React.FC<ComposerProps> = ({handle, over, chat, me, editing, onEdit, choosing, onChoose, insert, trouble, onTrouble, onWriting}) => {
    const [text, setText] = React.useState(() => draftOf(handle));

    // What has to be known before the text goes out, for as long as it is there.
    const [news, setNews] = React.useState('');
    const box = React.useRef<HTMLDivElement | null>(null);
    const field = () => fieldIn(box.current);

    // What a message says by now. It can have changed since somebody began to change it.
    const wasWritten = (post: ChatPost) => {
        const now = chat.posts.find((one) => one.id === post.id) ?? post;

        return now.message_source ?? now.message;
    };

    // Whether anything was written since the message to change was opened.
    const touched = React.useRef(false);
    const write = (next: string) => {
        if (over) {
            return;
        }
        touched.current = true;
        setText(next);
        onTrouble('');
        if (next === '') {
            setNews('');
        }
        if (editing) {
            keepChange(handle, editing.id, next === wasWritten(editing) ? null : next);
        } else {
            keepDraft(handle, next);
        }
    };

    const stopEditing = () => {
        if (editing) {
            endChange(handle, editing.id);
        }
        onEdit(null);
    };

    // When words came back into the field: those that were begun before a change that was
    // saved, or those of a change whose message was deleted. A press that was meant for
    // what stood there before is not for them.
    const back = React.useRef(-TWICE_MS);

    // The message being changed was deleted, by somebody else or on another
    // device. What it was being changed to is now what is being written; what it
    // said before stays deleted.
    const gone = editing !== null && !over && isGone(chat, editing, wasDeleted(editing.id));
    React.useEffect(() => {
        if (gone) {
            const changed = text.trim() !== wasWritten(editing).trim();
            if (changed) {
                keepDraft(handle, [draftOf(handle), text].filter(Boolean).join(' '));
            }
            back.current = draftOf(handle) === '' ? -TWICE_MS : performance.now();
            keepChange(handle, editing.id, null);
            onEdit(null);
            setNews(`The message you were changing was deleted.${changed ? ' This would be a new one.' : ''}`);
        }
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [gone]);

    // The stream that is on now may be another one than what is here was for.
    const room = React.useRef('');
    const old = draftIsOld(handle, chat) || (chat.loaded && room.current !== '' && room.current !== chat.room);
    React.useEffect(() => {
        if (old) {
            keepDraft(handle, '');
            setText('');
            onEdit(null);
            setNews('');
        }
        if (chat.loaded) {
            room.current = chat.room;
            if (!old && !editing) {
                // The same chat, back after its stream was away.
                keepDraft(handle, text);
            }
        }
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [old, chat.loaded, chat.room]);

    // Where nobody had written yet nothing else tells them apart than that the draft is gone.
    React.useEffect(() => {
        if (!over && !editing && room.current === '' && text !== draftOf(handle)) {
            setText(draftOf(handle));
        }
    });

    const waits = text !== '' && !over;
    React.useEffect(() => {
        onWriting(waits);
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [waits]);

    // A message to change takes the box, and what was being written comes
    // back after it, before the next key can add to what was there.
    const editingId = editing?.id || '';
    React.useLayoutEffect(() => {
        setText(editing ? changeOf(handle, editing.id) ?? wasWritten(editing) : draftOf(handle));
        if (editing) {
            setNews('');
        }
        touched.current = false;
        openedInChat(editingId);
        if (editingId !== '') {
            field()?.focus();
        }

        return () => openedInChat('');
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [editingId, handle]);

    React.useEffect(() => {
        if (insert.n > 0) {
            const at = field()?.selectionEnd ?? text.length;
            const before = text.slice(0, at);
            write(`${before}${before === '' || (/\s$/).test(before) ? '' : ' '}${insert.text} ${text.slice(at)}`);
            field()?.focus();
        }
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [insert.n]);

    const held = React.useRef(false);

    const send = () => {
        // The next words are for this box too. Without a text box that has the
        // cursor, Mattermost takes them for the channel.
        field()?.focus();
        if (held.current || performance.now() - back.current < TWICE_MS) {
            return;
        }
        if (over || isUnsure(handle) || (room.current !== '' && !chat.loaded)) {
            return;
        }
        const message = text.trim();
        const long = tooLong(message);
        if (message === '' || long !== '') {
            onTrouble(long);

            return;
        }
        if (editing) {
            onTrouble('');

            // Who only opened it and closes it again has nothing to save, whatever it says by now.
            const mine = touched.current || changeOf(handle, editing.id) !== null;
            if (mine && (message !== wasWritten(editing) || isChanging(editing.id))) {
                // Nothing is opened by itself: by then the cursor may be in another field.
                const {id} = editing;
                const again = () => (wasDeleted(id) ? '' : ' Edit the message again to go on with your change.');
                void editInChat(id, message).catch((reason) => {
                    if (!changeAlone(id, Date.now())) {
                        onTrouble(chatTrouble(reason) + again());
                    }
                });
            } else {
                keepChange(handle, editing.id, null);
            }
            back.current = draftOf(handle) === '' ? -TWICE_MS : performance.now();
            onEdit(null);
        } else {
            sayInChat(message, Date.now());
            write('');
        }
    };

    const onKeyPress = (event: React.KeyboardEvent) => {
        if (event.key !== 'Enter' || event.shiftKey || event.altKey || composing(event)) {
            return;
        }
        if (sendsOnCtrlEnter() && !event.ctrlKey && !event.metaKey) {
            return;
        }
        event.preventDefault();
        send();
    };
    const onKeyDown = (event: React.KeyboardEvent) => {
        held.current = event.key === 'Enter' && event.repeat;

        // Ctrl or ⌘ and Enter bring no keypress in every browser.
        if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !composing(event)) {
            event.preventDefault();
            send();
        } else if (event.key === 'Escape' && editing) {
            event.preventDefault();
            event.stopPropagation();
            stopEditing();
        } else if (event.key === 'ArrowUp' && text === '' && !editing && !over && !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey) {
            const last = [...chat.posts].reverse().find((post) => post.user_id === me.id);
            if (last) {
                event.preventDefault();
                onEdit(last);
            }
        }
    };

    const placeholder = 'Chat with everybody who watches';
    const plain = (
        <textarea
            id={FIELD}
            className='vntv-input vntv-chat-plain'
            rows={1}
            value={text}
            placeholder={placeholder}
            aria-label={placeholder}
            onChange={(event) => write(event.target.value)}
            onKeyPress={onKeyPress}
            onKeyDown={onKeyDown}
        />
    );
    const Native = page().Components?.Textbox;

    return (
        <div
            className='vntv-chat-foot'
            onMouseDown={keepCursor}
        >
            {editing ? (
                <div className='vntv-chat-editing'>
                    <span>{'Editing your message'}</span>
                    <button
                        type='button'
                        className='vntv-chat-tool'
                        aria-label='Stop editing'
                        title='Stop editing'
                        onClick={() => {
                            field()?.focus();
                            stopEditing();
                        }}
                    ><CloseIcon size={12}/></button>
                </div>
            ) : null}
            <div
                ref={box}
                className='vntv-chat-composer'
            >
                <div className='vntv-chat-field'>
                    {Native ? (
                        <OrPlain plain={plain}>
                            <Native
                                id={FIELD}
                                channelId={currentChannelId()}
                                value={text}
                                onChange={(event: {target: {value: string}}) => write(event.target.value)}
                                onKeyPress={onKeyPress}
                                onKeyDown={onKeyDown}
                                createMessage={placeholder}
                                emojiEnabled={true}
                                supportsCommands={false}
                                suggestionListPosition='top'
                                characterLimit={CHAT_MOST}
                                useChannelMentions={false}
                                hasLabels={false}
                            />
                        </OrPlain>
                    ) : plain}
                </div>
                <button
                    type='button'
                    className='vntv-chat-tool'
                    aria-label='Emoji'
                    aria-expanded={choosing}
                    title='Emoji'
                    onClick={() => {
                        // Closing it takes the search that has the cursor away.
                        field()?.focus();
                        onChoose();
                    }}
                ><SmileIcon size={18}/></button>
                <button
                    type='button'
                    className='vntv-chat-send'
                    aria-disabled={over || text.trim() === '' ? true : undefined}
                    onClick={() => {
                        held.current = false;
                        send();
                    }}
                >{editing ? 'Save' : 'Send'}</button>
            </div>
            <p
                className='vntv-chat-trouble'
                role='alert'
            >{over && text !== '' ? 'What you were writing was not sent.' : trouble || news}</p>
        </div>
    );
};

const Talk: React.FC<{handle: string; over: boolean; onWriting: (on: boolean) => void}> = ({handle, over, onWriting}) => {
    const chat = useStreamChat(over ? '' : handle);
    const identity = useIdentity();
    const me = {id: identity?.userId || currentUserId(), username: identity?.username || ''};
    const [editing, setEditing] = React.useState<ChatPost | null>(null);

    // What an emoji is being chosen for: a message's id, or the message being
    // written, or nothing.
    const [choosing, setChoosing] = React.useState<{post: ChatPost | null} | null>(null);
    const [insert, setInsert] = React.useState({text: '', n: 0});
    const [trouble, setTrouble] = React.useState('');
    const list = React.useRef<HTMLDivElement | null>(null);
    const lines = React.useRef<HTMLUListElement | null>(null);
    const today = useToday();

    // eslint-disable-next-line react-hooks/exhaustive-deps
    const days = React.useMemo(() => daysOf(chat.posts), [chat.posts, today]);
    const atEnd = React.useRef(true);
    const top = React.useRef(0);
    const seen = React.useRef(0);
    const [unread, setUnread] = React.useState(0);
    const last = chat.posts[chat.posts.length - 1];

    const toEnd = () => {
        const element = list.current;
        if (element) {
            element.scrollTop = element.scrollHeight;
            top.current = element.scrollTop;
            atEnd.current = true;
            setUnread(0);
        }
    };

    const nearEnd = (element: HTMLElement) => element.scrollHeight - element.scrollTop - element.clientHeight < NEAR;

    // The newest message stays in view for whoever is there, the reader's own
    // comes into view wherever they were, and everybody further up is left
    // alone and told how many more there are. Where only messages went, somebody
    // further up may be at the end of what is left.
    const waiting = chat.waiting.length;
    const drawn = React.useRef({newest: 0, waiting: 0});
    React.useLayoutEffect(() => {
        const newest = last?.create_at || 0;
        if (newest <= drawn.current.newest && waiting <= drawn.current.waiting && list.current && nearEnd(list.current)) {
            atEnd.current = true;
        }
        const own = waiting > drawn.current.waiting;
        drawn.current = {newest, waiting};
        if (atEnd.current || own) {
            toEnd();
        } else {
            setUnread(chat.posts.filter((post) => post.create_at > seen.current && post.user_id !== me.id).length);
        }
        if (atEnd.current) {
            seen.current = last?.create_at || 0;
        }
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [chat.posts, waiting]);

    // A picture that has loaded, and a panel made wider, move the end.
    React.useEffect(() => {
        if (!list.current || !lines.current || typeof ResizeObserver !== 'function') {
            return undefined;
        }
        const observer = new ResizeObserver(() => atEnd.current && toEnd());
        observer.observe(list.current);
        observer.observe(lines.current);

        return () => observer.disconnect();
    }, []);

    // Whoever chose, or did not, goes on writing. The search had the cursor, and
    // without one in a text box Mattermost takes the next words for the channel.
    const toField = () => fieldIn(list.current?.closest('.vntv-chat'))?.focus();

    const choose = (emoji: SoundEmoji) => {
        const post = choosing?.post;
        toField();
        setChoosing(null);
        if (post) {
            void reactInChat(post.id, emoji.name, true).catch((reason) => setTrouble(chatTrouble(reason)));
        } else {
            setInsert((before) => ({text: `:${emoji.name}:`, n: before.n + 1}));
        }
    };

    return (
        <>
            <div
                className='vntv-chat-view'
                onMouseDown={keepCursor}
            >
                <div
                    ref={list}
                    className='vntv-chat-list'
                    role='log'
                    aria-label='Chat with this stream'
                    tabIndex={0}
                    onScroll={(event) => {
                        // Only somebody going up leaves the end: messages and
                        // pictures that come in move it away from under them.
                        const {scrollTop} = event.currentTarget;
                        if (nearEnd(event.currentTarget)) {
                            atEnd.current = true;
                            seen.current = last?.create_at || 0;
                            setUnread(0);
                        } else if (scrollTop < top.current) {
                            atEnd.current = false;
                        }
                        top.current = scrollTop;
                    }}
                >
                    <ul
                        ref={lines}
                        className='vntv-chat-lines'
                    >
                        {chat.posts.flatMap((post, index) => [
                            days[index] ? (
                                <li
                                    key={dateOf(post.create_at, viewerZone())}
                                    className='vntv-chat-day'
                                >{days[index]}</li>
                            ) : null,
                            <Message
                                key={post.id}
                                post={post}
                                joined={days[index] === '' && follows(chat.posts[index - 1], post)}
                                me={me}
                                moderate={chat.moderate}
                                onEdit={(to) => {
                                    setEditing(to);
                                    toField();
                                }}
                                onReact={(to) => setChoosing({post: to})}
                                onDelete={(to) => {
                                    // Whoever deletes the message they are changing is done changing it.
                                    setEditing((now) => (now?.id === to.id ? null : now));
                                    void deleteInChat(to.id).catch((reason) => setTrouble(chatTrouble(reason)));
                                }}
                                onTrouble={setTrouble}
                            />,
                        ])}
                        {chat.waiting.map((one) => (
                            <OwnWaiting
                                key={one.key}
                                one={one}
                                me={me}
                                name={nameOf({user_id: me.id, who: me.username})}
                            />
                        ))}
                    </ul>
                </div>
                {chat.posts.length + waiting === 0 ? (
                    <p className='vntv-chat-empty'>
                        {over ? 'This chat is over.' : chat.problem || (chat.loaded ? `Everybody who watches can read and write here. ${goes(chat.lasts)}` : '')}
                    </p>
                ) : null}
                {unread > 0 ? (
                    <button
                        type='button'
                        className='vntv-chat-latest'
                        onClick={toEnd}
                    >{unread === 1 ? '1 new message' : `${unread} new messages`}</button>
                ) : null}
            </div>
            {choosing ? (
                <div
                    className='vntv-chat-chooser'
                    onMouseDown={keepCursor}
                    onKeyDown={(event) => {
                        if (event.key === 'Escape' && !composing(event)) {
                            event.preventDefault();
                            event.stopPropagation();
                            toField();
                            setChoosing(null);
                        }
                    }}
                >
                    <EmojiChooser onChoose={choose}/>
                </div>
            ) : null}
            <Composer
                handle={handle}
                over={over}
                chat={chat}
                me={me}
                editing={editing}
                onEdit={setEditing}
                choosing={choosing !== null}
                onChoose={() => setChoosing((open) => (open ? null : {post: null}))}
                insert={insert}
                trouble={trouble}
                onTrouble={setTrouble}
                onWriting={onWriting}
            />
        </>
    );
};

// The streamer's own switch. It says what is so once the server has answered,
// and a refusal under it.
export const StreamChatSwitch: React.FC<{on: boolean; onDone: () => void; label: string}> = ({on, onDone, label}) => {
    const [busy, setBusy] = React.useState(false);
    const [error, setError] = React.useState('');

    return (
        <>
            <button
                type='button'
                role='switch'
                className='vntv-switch'
                aria-checked={on}
                aria-disabled={busy ? true : undefined}
                onClick={() => {
                    if (busy) {
                        return;
                    }
                    setBusy(true);
                    setError('');
                    setStreamChatOn(!on).then(onDone).catch((reason) => setError(chatTrouble(reason))).finally(() => setBusy(false));
                }}
            >
                <span className='vntv-switch-label'>{label}</span>
                <span
                    className='vntv-switch-track'
                    aria-hidden={true}
                ><span className='vntv-switch-thumb'/></span>
            </button>
            {error === '' ? null : (
                <p
                    className='vntv-notice-error vntv-clips-streamer-said'
                    role='alert'
                >{error}</p>
            )}
        </>
    );
};

type Props = {
    // The live streams on the panel's screen, in order, Twitch's left out.
    streams: Stream[];
    audio: string | null;

    // The reader's own switch, while their streams can have a chat.
    own?: {on: boolean};
    onChanged: () => void;
};

// The stream whose chat is shown, or '', and whether that chat is over. going are
// the streams with a chat, while the box is open.
//
// Somebody may be in the middle of a sentence when their stream ends, its chat is
// turned off or another stream takes its place. So the box stays for as long as they
// are at it. When its chat is over it takes nothing more.
function useStaying(box: React.RefObject<HTMLElement | null>, next: string, going: string[]): {handle: string; over: boolean} {
    const [, look] = React.useReducer((count: number) => count + 1, 0);
    const shown = React.useRef('');
    const over = React.useRef(false);
    const here = useAtChat(box, over, () => shown.current !== next && look());
    if (next !== shown.current && !here.stays()) {
        shown.current = next;
        here.leave();
    }

    over.current = shown.current !== next && !going.includes(shown.current);

    return {handle: shown.current, over: over.current};
}

export const StreamChat: React.FC<Props> = ({streams, audio, own, onChanged}) => {
    const me = useIdentity();
    const box = React.useRef<HTMLElement | null>(null);
    const [hidden, setHidden] = React.useState(wasHidden);
    const [chosen, setChosen] = React.useState('');

    // The stream that words are waiting for. They are for its people, so no other
    // stream takes its place before they are sent, unless another is chosen.
    const [writing, setWriting] = React.useState(() => {
        chatPanelShown();
        chatStreams(streams);

        return draftFor();
    });
    const isOwn = (stream: Stream) => own !== undefined && !stream.alwaysOn && stream.linkSource === 'manual' && stream.userId === me?.userId;

    // One's own stream keeps the box while its chat is off: that is where it
    // is turned on again.
    const offered = streams.filter((stream) => stream.chat || isOwn(stream));
    const handle = chatHandle(offered.map((stream) => stream.handle), offered.some((one) => one.chat && one.handle === writing) ? writing : chosen, audio);
    const stream = offered.find((one) => one.handle === handle);
    const on = Boolean(stream?.chat);
    const going = hidden ? [] : offered.filter((one) => one.chat).map((one) => one.handle);
    const talk = useStaying(box, !hidden && on ? handle : '', going);

    // What was being written goes with its stream.
    React.useEffect(() => chatStreams(streams), [streams]);
    if (!stream && talk.handle === '') {
        return null;
    }

    return (
        <section
            ref={box}
            className='vntv-chat'
            aria-label='Stream chat'
            data-hidden={hidden ? 'true' : undefined}
        >
            <div className='vntv-chat-top'>
                <button
                    type='button'
                    className='vntv-chat-fold'
                    aria-expanded={!hidden}
                    title={hidden ? 'Show the chat' : 'Hide the chat'}
                    onClick={() => {
                        rememberHidden(!hidden);
                        setHidden(!hidden);
                    }}
                >
                    <ChevronIcon size={12}/>
                    <span>{'Stream chat'}</span>
                </button>
                {offered.length > 1 && !hidden ? (
                    <div
                        className='vntv-chat-streams'
                        role='group'
                        aria-label='Which stream’s chat'
                    >
                        {offered.map((one) => (
                            <button
                                key={one.handle}
                                type='button'
                                className='vntv-chat-stream'
                                aria-pressed={one.handle === (talk.handle || handle)}
                                onClick={() => {
                                    setWriting('');
                                    setChosen(one.handle);
                                }}
                            >{one.title}</button>
                        ))}
                    </div>
                ) : null}
                {own && stream && isOwn(stream) && !hidden ? (
                    <span className='vntv-chat-own'>
                        <StreamChatSwitch
                            on={own.on}
                            onDone={onChanged}
                            label={own.on ? 'On' : 'Off'}
                        />
                    </span>
                ) : null}
            </div>
            {talk.handle === '' ? null : (
                <Talk
                    key={talk.handle}
                    handle={talk.handle}
                    over={talk.over}
                    onWriting={(waits) => setWriting((before) => (waits ? talk.handle : before === talk.handle ? '' : before))}
                />
            )}
            {!hidden && !on && talk.handle === '' ? <p className='vntv-chat-off'>{'The chat of your streams is off. Nobody sees it until you turn it on.'}</p> : null}
        </section>
    );
};
