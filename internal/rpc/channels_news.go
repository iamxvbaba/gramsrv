package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// onChannelsEditChannelNews applies the Layer 235 channels.editChannelNews: any
// member who may change channel info toggles whether the broadcast channel is a
// "news" source, which projects as channel.in_news.
func (r *Router) onChannelsEditChannelNews(ctx context.Context, req *tg.ChannelsEditChannelNewsRequest) (tg.UpdatesClass, error) {
	return r.applyChannelAdminStateMutation(ctx, req.Channel, func(ctx context.Context, userID, channelID int64) (domain.Channel, error) {
		return r.deps.Channels.SetNews(ctx, userID, channelID, req.News)
	})
}
