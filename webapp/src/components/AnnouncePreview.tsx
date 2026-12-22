import React from 'react';

import {attachmentOf, messageOf, previewablePicture} from '../announceLogic';
import type {Announcement, Attachment} from '../announceLogic';

// The live preview beside the announcement editor: the post as Mattermost
// draws a bot's message with one message attachment. Inside the card come the
// author, the title, the text, the picture, the fields (each title with a
// colon after it) and the footer. The message, the card's pretext, text and
// fields' values go through Mattermost's own Markdown (window.PostUtils, which
// it exports for plugins); without it they show as typed. Either way they keep
// their single line breaks, as Mattermost's posts do, so a mention stands on
// its own line. Send a test to me shows the real thing in every app.

type PostUtils = {
    formatText?: (text: string, options?: Record<string, unknown>) => string;
    messageHtmlToComponent?: (html: string, options?: Record<string, unknown>) => React.ReactNode;
};

function postUtils(): PostUtils | null {
    const utils = (window as unknown as {PostUtils?: PostUtils}).PostUtils;

    return utils && typeof utils.formatText === 'function' && typeof utils.messageHtmlToComponent === 'function' ? utils : null;
}

// Links in the preview open nothing: it is a picture of a post.
const FORMAT = {markdown: true, mentionHighlight: false, atMentions: true, singleline: false};
const RENDER = {mentions: true, mentionHighlight: false, emoji: true, images: false, latex: false, inlinelatex: false};

const Markdown: React.FC<{text: string; className?: string}> = ({text, className}) => {
    const utils = postUtils();
    const drawn = React.useMemo(() => {
        if (!utils || text === '') {
            return null;
        }
        try {
            return utils.messageHtmlToComponent?.(utils.formatText?.(text, FORMAT) || '', RENDER) ?? null;
        } catch {
            return null;
        }
    }, [utils, text]);

    return (
        <div
            className={className}
            data-plain={drawn === null ? 'true' : undefined}
            onClickCapture={(event) => {
                if ((event.target as HTMLElement).closest('a')) {
                    event.preventDefault();
                }
            }}
        >{drawn ?? text}</div>
    );
};

const Picture: React.FC<{src: string; origin: string; className: string; alt: string}> = ({src, origin, className, alt}) => (
    previewablePicture(src, origin) ? (
        <img
            className={className}
            src={src}
            alt={alt}
        />
    ) : null
);

const Card: React.FC<{card: Attachment; origin: string}> = ({card, origin}) => (
    <div className='vntv-announce-attachment'>
        {card.pretext ? (
            <Markdown
                className='vntv-announce-pretext'
                text={card.pretext}
            />
        ) : null}
        <div
            className='vntv-announce-card'
            style={card.color ? {borderLeftColor: card.color} : undefined}
        >
            <div className='vntv-announce-card-main'>
                {card.author_name || card.author_icon ? (
                    <div className='vntv-announce-author'>
                        <Picture
                            className='vntv-announce-author-icon'
                            src={card.author_icon}
                            origin={origin}
                            alt=''
                        />
                        <span className={card.author_link ? 'vntv-announce-link' : undefined}>{card.author_name}</span>
                    </div>
                ) : null}
                {card.title ? (
                    <div className={card.title_link ? 'vntv-announce-title vntv-announce-link' : 'vntv-announce-title'}>{card.title}</div>
                ) : null}
                {card.text ? (
                    <Markdown
                        className='vntv-announce-text'
                        text={card.text}
                    />
                ) : null}
                <Picture
                    className='vntv-announce-image'
                    src={card.image_url}
                    origin={origin}
                    alt=''
                />
                {card.fields.length > 0 ? (
                    <div className='vntv-announce-fields'>
                        {card.fields.map((field, index) => (
                            <div
                                key={index}
                                className='vntv-announce-field-shown'
                                data-short={field.short ? 'true' : undefined}
                            >
                                <div className='vntv-announce-field-title'>{field.title ? `${field.title}:` : ''}</div>
                                <Markdown
                                    className='vntv-announce-field-value'
                                    text={field.value}
                                />
                            </div>
                        ))}
                    </div>
                ) : null}
                {card.footer || card.footer_icon ? (
                    <div className='vntv-announce-footer'>
                        <Picture
                            className='vntv-announce-footer-icon'
                            src={card.footer_icon}
                            origin={origin}
                            alt=''
                        />
                        <span>{card.footer}</span>
                    </div>
                ) : null}
            </div>
            <Picture
                className='vntv-announce-thumb'
                src={card.thumb_url}
                origin={origin}
                alt=''
            />
        </div>
    </div>
);

type Props = {
    announcement: Announcement;
    botName: string;
    origin: string;
};

export const AnnouncePreview: React.FC<Props> = ({announcement, botName, origin}) => {
    const message = messageOf(announcement);
    const card = attachmentOf(announcement);

    return (
        <div
            className='vntv-announce-post'
            aria-label='Preview'
            role='group'
        >
            <span
                className='vntv-announce-avatar'
                aria-hidden={true}
            >{(botName.trim()[0] || 'M').toUpperCase()}</span>
            <div className='vntv-announce-post-body'>
                <div className='vntv-announce-who'>
                    <strong>{botName}</strong>
                    <span className='vntv-announce-bot'>{'BOT'}</span>
                </div>
                {message ? (
                    <Markdown
                        className='vntv-announce-message'
                        text={message}
                    />
                ) : null}
                {card ? (
                    <Card
                        card={card}
                        origin={origin}
                    />
                ) : null}
                {!message && !card ? <p className='vntv-admin-line vntv-admin-quiet'>{'Nothing to post yet.'}</p> : null}
            </div>
        </div>
    );
};
