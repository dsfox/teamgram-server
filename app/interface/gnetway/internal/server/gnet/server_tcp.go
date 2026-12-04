// Copyright (c) 2021-present,  Teamgram Studio (https://teamgram.io).
//  All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//   http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package gnet

import (
	"encoding/binary"
	"errors"

	"github.com/teamgram/teamgram-server/app/interface/gnetway/internal/server/gnet/codec"

	"github.com/panjf2000/gnet/v2"
	"github.com/zeromicro/go-zero/core/logx"
)

func (s *Server) onTcpData(ctx *connContext, c gnet.Conn) (action gnet.Action) {
	// ice9: a fake-TLS opening, and everything that comes after one (#96)
	if handled, action := s.fakeTLSIn(ctx, c); handled {
		return action
	}
	if ctx.codec == nil {
		// ice9: answers the plain HTTP GET /key with the server's own key (#244)
		if buf, _ := c.Peek(-1); len(buf) > 0 {
			switch askedForKey(buf) {
			case keyPartial:
				return gnet.None
			case keyWhole:
				if _, err := c.Write(s.handshake.keyAnswer); err != nil {
					logx.Errorf("conn(%s) GET /key could not be answered: %v", c, err)
				} else {
					logx.Infof("conn(%s) GET /key answered", c)
				}
				return gnet.Close
			case keyTooLong:
				return gnet.Close
			}
		}

		var (
			err error
		)
		ctx.codec, err = codec.CreateCodec(c)
		if err != nil {
			if errors.Is(err, codec.ErrUnexpectedEOF) {
				metricCodecDecodeError.Inc("tcp", classifyCodecError(err))
				return gnet.None
			}

			metricCodecDecodeError.Inc("tcp", classifyCodecError(err))
			logx.Errorf("conn(%s) create codec error: %v", c, err)
			return gnet.Close
		}
	}

	for {
		needAck, frame, err := ctx.codec.Decode(c)
		if err != nil {
			if errors.Is(err, codec.ErrUnexpectedEOF) {
				metricCodecDecodeError.Inc("tcp", classifyCodecError(err))
				return gnet.None
			}

			metricCodecDecodeError.Inc("tcp", classifyCodecError(err))
			logx.Errorf("conn(%s) frame is error: %v", c, err)
			action = gnet.Close
			return
		} else if frame == nil {
			logx.Debugf("conn(%s) frame is nil", c)
			break
		}

		//msg2, ok := frame.(*mtproto.MTPRawMessage)
		//if !ok {
		//	logx.Errorf("conn(%s) recv error: msg2 not codec.MTPRawMessage type", c)
		//	action = gnet.Close
		//	return
		//}
		// logx.Infof("conn(%s) recv frame: %s", c, msg2.String())

		action = s.onMTPRawMessage(ctx, c, int64(binary.LittleEndian.Uint64(frame)), needAck, frame)
		if action == gnet.Close {
			logx.Errorf("conn(%s) onMTPRawMessage - error: action == gnet.Close", c)
			return
		}
	}

	return gnet.None
}
