import type { ReactNode } from "react";
import { formatAgo } from "../../format";
import { ShareChip } from "../../components/ShareControl";
import { CategoryPicker } from "../../components/CategoryPicker";
import type { ShareStatus } from "../../api/share";
import type { Video } from "../../api/types";
import { ChannelLink } from "../../components/ChannelLink";

// MetaHeader is the title, and under it one line: whose video it is, when it
// aired and its category on the left, the actions (children) on the right.
//
// onOpenChannel is optional and passed straight to ChannelLink, which renders
// plain text without it.
//
// onPickCategory is NOT optional, deliberately. The category is the one fact on
// this line that is always correctable — the Player is the only place it can be
// — so a header with no way to set it would be a state the app never wants.
export function MetaHeader({
  video,
  shareStatus,
  onOpenChannel,
  onPickCategory,
  children,
}: {
  video: Video;
  shareStatus: ShareStatus;
  onOpenChannel?: (channelId: string) => void;
  onPickCategory: (category: string) => void;
  children: ReactNode;
}) {
  return (
    <div className="playmeta">
      <div className="playtitle">
        <h1>{video.title}</h1>
        <ShareChip status={shareStatus} />
      </div>
      <div className="playline">
        <div className="by">
          <ChannelLink
            channelId={video.channel_id}
            name={video.channel_name}
            onOpenChannel={onOpenChannel}
          />
          {/* Unknown for some live streams and premieres. */}
          {video.published_at ? (
            <span>{formatAgo(video.published_at)}</span>
          ) : null}
          <CategoryPicker category={video.category} onPick={onPickCategory} />
        </div>
        <div className="playacts">{children}</div>
      </div>
    </div>
  );
}
