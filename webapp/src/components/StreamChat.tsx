import React from 'react';

import {setStreamChatOn} from '../client';
import {wantEmojiIn} from '../emoji';
import {openHashtag} from '../hashtagOpen';
import {useIdentity} from '../identity';
import {composing} from '../keys';
import {currentChannelId, currentUserId, displayNameOf, profileOf, sendsOnCtrlEnter} from '../mattermost';
import {chatTrouble, deleteInChat, draftOf, editInChat, keepDraft, reactInChat, sayInChat, settleWaiting, useStreamChat} from '../streamChat';
import {CHAT_MOST, chatHandle, follows, reactedOf, reactedWords, tooLong} from '../streamChatLogic';
import type {Chat, Waiting} from '../streamChatLogic';
import {clockTime, postedAt, viewerZone} from '../time';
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
// stream is over.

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
// server's own, is asked for.
function useDrawnEmoji(of: React.DependencyList): React.RefObject<HTMLDivElement | null> {
    const box = React.useRef<HTMLDivElement | null>(null);
    React.useEffect(() => wantEmojiIn(box.current?.innerText || ''), of); // eslint-disable-line react-hooks/exhaustive-deps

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
    onTrouble: (words: string) => void;
};

const Message: React.FC<MessageProps> = ({post, joined, me, moderate, onEdit, onReact, onTrouble}) => {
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
                {joined ? null : (
                    <div className='vntv-chat-head'>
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
                )}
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
                                void deleteInChat(post.id).catch((reason) => onTrouble(chatTrouble(reason)));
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

type ComposerProps = {
    handle: string;
    chat: Chat;
    me: {id: string; username: string};
    editing: ChatPost | null;
    onEdit: (post: ChatPost | null) => void;
    choosing: boolean;
    onChoose: () => void;
    insert: {text: string; n: number};
    trouble: string;
    onTrouble: (words: string) => void;
};

const Composer: React.FC<ComposerProps> = ({handle, chat, me, editing, onEdit, choosing, onChoose, insert, trouble, onTrouble}) => {
    const [text, setText] = React.useState(() => draftOf(handle));
    const box = React.useRef<HTMLDivElement | null>(null);
    const field = () => box.current?.querySelector<HTMLTextAreaElement>('textarea') || null;
    const write = (next: string) => {
        setText(next);
        onTrouble('');
        if (!editing) {
            keepDraft(handle, next);
        }
    };

    // A message to change takes the box, and what was being written comes
    // back after it.
    const editingId = editing?.id || '';
    React.useEffect(() => {
        setText(editing ? editing.message_source ?? editing.message : draftOf(handle));
        if (editingId !== '') {
            field()?.focus();
        }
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

    const send = () => {
        const message = text.trim();
        const long = tooLong(message);
        if (message === '' || long !== '') {
            onTrouble(long);

            return;
        }
        if (editing) {
            if (message !== (editing.message_source ?? editing.message)) {
                void editInChat(editing.id, message).catch((reason) => onTrouble(chatTrouble(reason)));
            }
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
        // Ctrl or ⌘ and Enter bring no keypress in every browser.
        if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !composing(event)) {
            event.preventDefault();
            send();
        } else if (event.key === 'Escape' && editing) {
            event.preventDefault();
            event.stopPropagation();
            onEdit(null);
        } else if (event.key === 'ArrowUp' && text === '' && !editing && !event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey) {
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
        <div className='vntv-chat-foot'>
            {editing ? (
                <div className='vntv-chat-editing'>
                    <span>{'Editing your message'}</span>
                    <button
                        type='button'
                        className='vntv-chat-tool'
                        aria-label='Stop editing'
                        title='Stop editing'
                        onClick={() => onEdit(null)}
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
                    onClick={onChoose}
                ><SmileIcon size={18}/></button>
                <button
                    type='button'
                    className='vntv-chat-send'
                    aria-disabled={text.trim() === '' ? true : undefined}
                    onClick={send}
                >{editing ? 'Save' : 'Send'}</button>
            </div>
            <p
                className='vntv-chat-trouble'
                role='alert'
            >{trouble}</p>
        </div>
    );
};

const Talk: React.FC<{handle: string}> = ({handle}) => {
    const chat = useStreamChat(handle);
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

    // The newest message stays in view for whoever is there, the reader's own
    // comes into view wherever they were, and everybody further up is left
    // alone and told how many more there are.
    const waiting = chat.waiting.length;
    React.useLayoutEffect(() => {
        if (atEnd.current || waiting > 0) {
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

    // The message being changed was deleted by somebody else.
    React.useEffect(() => {
        if (editing && !chat.posts.some((post) => post.id === editing.id)) {
            setEditing(null);
        }
    }, [chat.posts, editing]);

    const choose = (emoji: SoundEmoji) => {
        const post = choosing?.post;
        setChoosing(null);
        if (post) {
            void reactInChat(post.id, emoji.name, true).catch((reason) => setTrouble(chatTrouble(reason)));
        } else {
            setInsert((before) => ({text: `:${emoji.name}:`, n: before.n + 1}));
        }
    };

    return (
        <>
            <div className='vntv-chat-view'>
                <div
                    ref={list}
                    className='vntv-chat-list'
                    role='log'
                    aria-label='Chat with this stream'
                    tabIndex={0}
                    onScroll={(event) => {
                        // Only somebody going up leaves the end: messages and
                        // pictures that come in move it away from under them.
                        const {scrollHeight, scrollTop, clientHeight} = event.currentTarget;
                        if (scrollHeight - scrollTop - clientHeight < NEAR) {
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
                        {chat.posts.map((post, index) => (
                            <Message
                                key={post.id}
                                post={post}
                                joined={follows(chat.posts[index - 1], post)}
                                me={me}
                                moderate={chat.moderate}
                                onEdit={setEditing}
                                onReact={(to) => setChoosing({post: to})}
                                onTrouble={setTrouble}
                            />
                        ))}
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
                        {chat.problem || (chat.loaded ? 'Everybody who watches can read and write here. It’s deleted when the stream ends.' : '')}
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
                    onKeyDown={(event) => {
                        if (event.key === 'Escape' && !composing(event)) {
                            event.preventDefault();
                            event.stopPropagation();
                            setChoosing(null);
                        }
                    }}
                >
                    <EmojiChooser onChoose={choose}/>
                </div>
            ) : null}
            <Composer
                key={handle}
                handle={handle}
                chat={chat}
                me={me}
                editing={editing}
                onEdit={setEditing}
                choosing={choosing !== null}
                onChoose={() => setChoosing((open) => (open ? null : {post: null}))}
                insert={insert}
                trouble={trouble}
                onTrouble={setTrouble}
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

export const StreamChat: React.FC<Props> = ({streams, audio, own, onChanged}) => {
    const me = useIdentity();
    const [hidden, setHidden] = React.useState(wasHidden);
    const [chosen, setChosen] = React.useState('');
    const isOwn = (stream: Stream) => own !== undefined && !stream.alwaysOn && stream.linkSource === 'manual' && stream.userId === me?.userId;

    // One's own stream keeps the box while its chat is off: that is where it
    // is turned on again.
    const offered = streams.filter((stream) => stream.chat || isOwn(stream));
    const handle = chatHandle(offered.map((stream) => stream.handle), chosen, audio);
    const stream = offered.find((one) => one.handle === handle);
    if (!stream) {
        return null;
    }

    const on = Boolean(stream.chat);

    return (
        <section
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
                                aria-pressed={one.handle === handle}
                                onClick={() => setChosen(one.handle)}
                            >{one.title}</button>
                        ))}
                    </div>
                ) : null}
                {own && isOwn(stream) && !hidden ? (
                    <span className='vntv-chat-own'>
                        <StreamChatSwitch
                            on={own.on}
                            onDone={onChanged}
                            label={own.on ? 'On' : 'Off'}
                        />
                    </span>
                ) : null}
            </div>
            {!hidden && on ? <Talk handle={handle}/> : null}
            {!hidden && !on ? <p className='vntv-chat-off'>{'The chat of your streams is off. Nobody sees it until you turn it on.'}</p> : null}
        </section>
    );
};
