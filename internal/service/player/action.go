package player

import (
	"context"
	"dst-admin-go/internal/service/game"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

type Action struct {
	LevelName   string `json:"levelName"`
	UserID      string `json:"kuId"`
	Name        string `json:"action"`
	Destination string `json:"destination"`
}

var (
	ErrInvalidAction = errors.New("玩家操作或目标无效")
	ErrPlayerGone    = errors.New("玩家已离开当前世界，请刷新玩家列表")
	ErrActionFailed  = errors.New("游戏未能执行玩家操作")
	actionID         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)
)

// Use the selected entity directly. ConsoleCommandPlayer can prefer a debug
// selection over ThePlayer, or fall back to the first player in the world.
func (a Action) command() (string, error) {
	if !actionID.MatchString(a.UserID) {
		return "", ErrInvalidAction
	}
	var body string
	switch a.Name {
	case "detail":
		body = "local d=GetPlayerData(id,k) if not d.success then return 'gone' end return ToJSONStr(d)"
	case "godOn", "godOff":
		value := "false"
		if a.Name == "godOn" {
			value = "true"
		}
		body = "local h=p.components.health local v=" + value + " if h.invincible~=v then h:SetInvincible(v) end assert(h.invincible==v)"
	case "kick":
		body = "assert(TheNet:Kick(id)~=false)"
	case "kill":
		body = "assert(not p:HasTag('playerghost')) p:PushEvent('death')"
	case "respawn":
		body = "assert(p:HasTag('playerghost')) p:PushEvent('respawnfromghost')"
	case "despawn":
		body = "assert(p.components.playercontroller) c_despawn(p)"
	case "health", "hunger", "sanity":
		body = "assert(not p:HasTag('playerghost')) p.components." + a.Name + ":SetPercent(1)"
	case "moisture":
		body = "assert(not p:HasTag('playerghost')) p.components.moisture:SetPercent(0)"
	case "temperature":
		body = "assert(not p:HasTag('playerghost')) p.components.temperature:SetTemperature(25)"
	case "drop":
		body = "p.components.inventory:DropEverything()"
	case "resetSkills":
		body = "require('debugcommands') local old=ThePlayer ThePlayer=p local ok=pcall(function() assert(ConsoleCommandPlayer()==p) d_resetskilltree() end) ThePlayer=old assert(ok)"
	case "goto", "next":
		if !actionID.MatchString(a.Destination) {
			return "", ErrInvalidAction
		}
		if a.Name == "goto" {
			body = "local uid='" + a.Destination + "' local d=UserToPlayer(uid) if not d or d.userid~=uid then return 'gone' end assert(c_goto(d,p))"
		} else {
			body = "local d=c_findnext('" + a.Destination + "',nil,p) assert(d and d.Transform and c_goto(d,p))"
		}
	default:
		return "", ErrInvalidAction
	}
	return "local id='" + a.UserID + "' local ok,r=pcall(function() local p=UserToPlayer(id) " +
		"if not p or p.userid~=id or not p:IsValid() then return 'gone' end " + body +
		" end) print(k..(ok and (r or 'ok') or 'error'))", nil
}

// An acknowledgement is sent by the same Lua invocation that resolved the
// player. Do not repeat a side effect when the log reply is delayed or lost.
func (p *PlayerService) RunAction(ctx context.Context, cluster string, action Action, process game.Process) (json.RawMessage, error) {
	command, err := action.command()
	if err != nil {
		return nil, err
	}
	up, err := process.Status(cluster, action.LevelName)
	if err != nil {
		return nil, err
	}
	if !up {
		return nil, ErrOffline
	}
	var data json.RawMessage
	err = p.readReplies(ctx, cluster, action.LevelName, process, command, func(reply string) (bool, error) {
		reply = strings.TrimSpace(reply)
		switch reply {
		case "gone":
			return false, ErrPlayerGone
		case "error":
			return false, ErrActionFailed
		}
		if action.Name != "detail" {
			if reply != "ok" {
				return false, ErrActionFailed
			}
			return true, nil
		}
		var result struct {
			UserID  string          `json:"kuid"`
			Success bool            `json:"success"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal([]byte(reply), &result) != nil || result.UserID != action.UserID || !result.Success || len(result.Data) == 0 {
			return false, errors.New("玩家详情回执无效")
		}
		data = result.Data
		return true, nil
	})
	return data, err
}
