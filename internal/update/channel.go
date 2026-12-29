package update

import (
	"modavd/internal/errs"
	"modavd/internal/jsonord"
	"modavd/internal/root"
)

// Update channels. Stable has releases only; beta has the previews (X.Y.Z-beta.K) too, whichever is newer. MirrorChyan
// calls its channels the same.
const (
	ChannelStable = "stable"
	ChannelBeta   = "beta"
)

// channelKey is the root's channel in mas-avd.json, absent for stable. It belongs to the root and not to the user, so
// that one root can follow the previews while another stays on releases. It is not in the per-user update-settings.json
// either because a manager that does not know a key there refuses to save that file.
const channelKey = "updateChannel"

// CheckChannel is channel when it is ChannelStable or ChannelBeta, else invalid_argument.
func CheckChannel(channel string) (string, error) {
	switch channel {
	case ChannelStable, ChannelBeta:
		return channel, nil
	}
	return "", errs.Newf(errs.InvalidArgument, "更新通道只能是 %s 或 %s，收到「%s」", ChannelStable, ChannelBeta, channel)
}

// SavedChannel is the root's channel: stable when nothing, or nothing known, is saved.
func SavedChannel(r *root.Root) string {
	o, err := r.ReadMetadata()
	if err != nil {
		return ChannelStable
	}
	if s, _ := o.Obj().Get(channelKey).Str(); s == ChannelBeta {
		return ChannelBeta
	}
	return ChannelStable
}

// SaveChannel sets the root's channel.
func SaveChannel(r *root.Root, channel string) error {
	if !supported() {
		return errs.New(errs.Unsupported, "当前平台暂不支持保存更新设置")
	}
	channel, err := CheckChannel(channel)
	if err != nil {
		return err
	}
	if channel == SavedChannel(r) {
		return nil
	}
	if _, err := r.EnsureMetadata(); err != nil {
		return err
	}
	return r.UpdateMetadata(func(o *jsonord.Obj) error {
		if channel == ChannelStable {
			o.Delete(channelKey)
		} else {
			o.Set(channelKey, jsonord.NewString(channel))
		}
		return nil
	})
}

// channel is the channel in effect: this run's, else the root's. Another program that installs for the user and does
// not name one gets releases.
func (u *Updater) channel() string {
	switch {
	case u.Opt.Channel != "":
		return u.Opt.Channel
	case u.Opt.AutoMASVersion != "":
		return ChannelStable
	}
	return SavedChannel(u.Root)
}

// onChannel is whether v may be offered on the channel in effect.
func (u *Updater) onChannel(v Version) bool { return !v.Preview() || u.channel() == ChannelBeta }
