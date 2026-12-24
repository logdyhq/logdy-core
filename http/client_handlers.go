package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

const LOGDY_CONFIG_ENV_FILE = "logdy.config.json"

func handleCheckPass(uiPass string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		utils.Logger.Debug("/api/check-pass")
		pass := r.URL.Query().Get("password")
		if uiPass == "" {
			w.WriteHeader(200)
			return
		}

		if pass == "" || !secretEqual(uiPass, pass) {
			utils.Logger.WithFields(logrus.Fields{
				"ip": r.RemoteAddr,
				"ua": r.Header.Get("user-agent"),
			}).Info("Client denied")
			w.WriteHeader(http.StatusForbidden)
			return
		}

		w.WriteHeader(200)
	}
}

func handleStatus(config *Config, clients *ClientsStruct) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {

		utils.Logger.Debug("/api/status")

		configStr := ""
		// A mode can bring its own layout (docker does). The file always wins: this
		// is what the UI shows when the user has not saved a layout yet.
		if config.DefaultLayout != nil && (config.ConfigFilePath == "" || !utils.FileExists(config.ConfigFilePath)) {
			configStr = string(config.DefaultLayout)
		}

		if config.ConfigFilePath != "" {
			utils.Logger.WithFields(logrus.Fields{
				"file": config.ConfigFilePath,
			}).Debug("Reading config file")
			configStr = utils.LoadFile(config.ConfigFilePath)
		} else if utils.FileExists(LOGDY_CONFIG_ENV_FILE) {
			utils.Logger.WithFields(logrus.Fields{
				"file": LOGDY_CONFIG_ENV_FILE,
			}).Info("Loading local env file")
			configStr = utils.LoadFile(LOGDY_CONFIG_ENV_FILE)
		}

		// The layout carries the column JavaScript and data-derived names, and
		// the UI fetches the status before it has checked the password. Only an
		// authenticated caller gets it; the UI refetches after login.
		if config.UiPass != "" {
			bearer, _ := strings.CutPrefix(r.Header.Get(API_KEY_HEADER_NAME), "Bearer ")
			if !secretEqual(r.URL.Query().Get("password"), config.UiPass) && !secretEqual(bearer, config.UiPass) {
				configStr = ""
			}
		}

		newVersion, _ := utils.IsNewVersionAvailable()

		initMsg, _ := json.Marshal(models.InitMessage{
			BaseMessage: models.BaseMessage{
				MessageType: models.MessageTypeInit,
			},
			AnalyticsEnabled:   !config.AnalyticsDisabled,
			AuthRequired:       config.UiPass != "",
			ConfigStr:          configStr,
			MiddlewaresApplied: clients.ColumnsLoader().Current().HasMiddlewares(),
			// The picker is only useful when a source can actually reach a
			// daemon: in every other mode the endpoints answer 503.
			DockerEnabled: config.Docker != nil,
			ApiPrefix:     config.HttpPathPrefix,
			UiTitle:       config.UiTitle,
			UpdateVersion: newVersion,
		})

		w.Header().Add("content-type", "application/json")
		w.Write(initMsg)
	}
}

func handleWs(uiPass string, clients *ClientsStruct) func(w http.ResponseWriter, r *http.Request) {

	wsUpgrader := websocket.Upgrader{
		// permessage-deflate (RFC 7692) when the client asks for it: the row
		// consumers' JSON bulks shrink several-fold; a browser's tiny signal
		// frames cost a few bytes more, so the negotiation is the client's choice
		EnableCompression: true,
		ReadBufferSize:    1024,
		WriteBufferSize:   1024,
		// The browser's Origin must match the request host — what stops a
		// page on another site from hijacking this websocket (the rows of
		// every log are the prize). --cors-origin names origins that are
		// admitted as well. Non-browser clients send no Origin and are allowed.
		CheckOrigin: sameOriginRequest,
	}
	return func(w http.ResponseWriter, r *http.Request) {

		if uiPass != "" {
			pass := r.URL.Query().Get("password")
			if pass == "" || !secretEqual(uiPass, pass) {
				utils.Logger.WithFields(logrus.Fields{
					"ip": r.RemoteAddr,
					"ua": r.Header.Get("user-agent"),
				}).Info("Client denied")
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}

		// Upgrade the HTTP connection to a WebSocket connection.
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			fmt.Println(err)
			return
		}

		// the browser UI only listens; a client that writes a message would
		// only be able to grow the connection's read buffer
		conn.SetReadLimit(1 << 20)

		utils.Logger.Info("New Web UI client connected")

		// The signal handshake: the socket only says that records arrived.
		// The Web UI reads the rows over HTTP; external consumers keep the
		// rows with should_follow=true.
		query := r.URL.Query()
		signal := query.Get("signal") == "1"
		var ch *Client
		if signal {
			ch = clients.JoinWith(0, true, true)
		} else {
			ch = clients.Join(100, query.Get("should_follow") == "true")
		}
		clientId := ch.id

		bts, err := json.Marshal(models.ClientJoined{
			BaseMessage: models.BaseMessage{
				MessageType: models.MessageTypeClientJoined,
			},
			ClientId: ch.id,
		})

		if err != nil {
			fmt.Println(err)
			return
		}

		err = conn.WriteMessage(1, bts)

		if err != nil {
			fmt.Println(err)
			return
		}

		go func(clienId string) {
			for {
				time.Sleep(1 * time.Second)
				_, _, err := conn.ReadMessage()
				utils.Logger.Error(err)
				if err != nil {
					utils.Logger.Debug(err)
					utils.Logger.WithField("client_id", clientId).Info("Closed client")
					clients.Close(clientId)
					return
				}
			}
		}(clientId)

		mtx := sync.Mutex{}

		go func(clientId string) {
			for {
				time.Sleep(1 * time.Second)
				if ch.cursor() == CURSOR_STOPPED {
					bts, err = json.Marshal(models.ClientMsgStatus{
						BaseMessage: models.BaseMessage{
							MessageType: models.MessageTypeClientMsgStatus,
						},
						Client: clients.ClientStats(ch.id),
						Stats:  clients.Stats(),
					})
					if err != nil {
						fmt.Println("Error while serializing message", err)
						continue
					}

					mtx.Lock()
					err = conn.WriteMessage(1, bts)
					mtx.Unlock()

					if err != nil {
						utils.Logger.Error("Err", err)
						clients.Close(clientId)
						utils.Logger.WithField("client_id", clientId).Info("Closed client")
						break
					}

				}
			}
		}(clientId)

		for {
			var msgs []models.Message
			select {
			case payload, ok := <-ch.payloadCh:
				if !ok || payload == nil {
					return
				}
				mtx.Lock()
				err := conn.WriteMessage(1, payload)
				mtx.Unlock()
				if err != nil {
					utils.Logger.Error("Err", err)
					clients.Close(clientId)
					utils.Logger.WithField("client_id", clientId).Info("Closed client")
					return
				}
				bts, err := json.Marshal(models.ClientMsgStatus{
					BaseMessage: models.BaseMessage{
						MessageType: models.MessageTypeClientMsgStatus,
					},
					Client: clients.ClientStats(ch.id),
					Stats:  clients.Stats(),
				})
				if err != nil {
					fmt.Println("Error while serializing message", err)
					continue
				}
				mtx.Lock()
				err = conn.WriteMessage(1, bts)
				mtx.Unlock()
				if err != nil {
					utils.Logger.Error("Err", err)
					clients.Close(clientId)
					utils.Logger.WithField("client_id", clientId).Info("Closed client")
					return
				}
				continue
			case msgs = <-ch.ch:
			case frame := <-ch.signalCh:
				bts, err := json.Marshal(frame)
				if err != nil {
					fmt.Println("Error while serializing message", err)
					continue
				}
				mtx.Lock()
				err = conn.WriteMessage(1, bts)
				mtx.Unlock()
				if err != nil {
					utils.Logger.Error("Err", err)
					clients.Close(clientId)
					utils.Logger.WithField("client_id", clientId).Info("Closed client")
					break
				}
				continue
			}
			bulk := models.MessageBulk{
				BaseMessage: models.BaseMessage{
					MessageType: models.MessageTypeLogBulk,
				},
				Messages: msgs,
				Status:   clients.Stats(),
			}

			utils.Logger.WithField("count", len(msgs)).Debug("Received messages")

			if utils.Logger.Level <= logrus.DebugLevel {
				for _, msg := range msgs {
					mbts, _ := json.Marshal(msg)
					utils.Logger.WithFields(logrus.Fields{
						"msg":      utils.Trunc(string(mbts), 45),
						"clientId": clientId,
					}).Debug("Sending message through WebSocket")
				}
			}

			bts, err := json.Marshal(bulk)
			if err != nil {
				fmt.Println("Error while serializing message", err)
				continue
			}

			mtx.Lock()
			err = conn.WriteMessage(1, bts)

			if err != nil {
				utils.Logger.Error("Err", err)
				clients.Close(clientId)
				utils.Logger.WithField("client_id", clientId).Info("Closed client")
				break
			}

			bts, err = json.Marshal(models.ClientMsgStatus{
				BaseMessage: models.BaseMessage{
					MessageType: models.MessageTypeClientMsgStatus,
				},
				Client: clients.ClientStats(ch.id),
				Stats:  clients.Stats(),
			})

			if err != nil {
				fmt.Println("Error while serializing message", err)
				continue
			}

			err = conn.WriteMessage(1, bts)
			mtx.Unlock()

			if err != nil {
				utils.Logger.Error("Err", err)
				clients.Close(clientId)
				utils.Logger.WithField("client_id", clientId).Info("Closed client")
				break
			}
		}

	}
}

func handleClientSettingsSave(uiPass string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		// the saved layout carries TypeScript column handlers that run in this
		// process on every record: it must not be writable by a page on
		// another origin or by a caller without the UI password
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		type Req struct {
			Layout string `json:"layout"`
		}

		var p Req

		err := decodeJSONBody(r, &p, 1<<20)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		err = os.WriteFile(LOGDY_CONFIG_ENV_FILE, []byte(p.Layout), 0644)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// the clients read the layout through a throttled loader: a save must
		// apply now, not within the stat interval
		if Clients != nil {
			if loader := Clients.ColumnsLoader(); loader != nil {
				loader.Refresh()
			}
		}

		path, err := os.Getwd()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{
			"location": path + string(os.PathSeparator) + LOGDY_CONFIG_ENV_FILE,
		})
	}
}

func handleClientStatus(clients *ClientsStruct) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		cl := getClientOrErr(r, w, clients)
		if cl == nil {
			return
		}

		status := r.URL.Query().Get("status")

		switch status {
		case string(CURSOR_FOLLOWING):
			clients.ResumeFollowing(cl.id, r.URL.Query().Has("from_cursor"))
		case string(CURSOR_STOPPED):
			clients.PauseFollowing(cl.id)
		default:
			utils.Logger.Error("Unrecognized status")
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		w.WriteHeader(http.StatusOK)
	}
}

func handleClientLoad(clients *ClientsStruct) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		cl := getClientOrErr(r, w, clients)
		if cl == nil {
			return
		}

		start := r.URL.Query().Get("start")
		count := r.URL.Query().Get("count")

		startInt, err := strconv.Atoi(start)
		if err != nil {
			utils.Logger.Error("Invalid start")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		countInt, err := strconv.Atoi(count)
		if err != nil {
			utils.Logger.Error("Invalid count")
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		clients.Load(cl.id, startInt, countInt, true)

		w.WriteHeader(http.StatusOK)
	}
}

func handleClientPeek(clients *ClientsStruct) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		cl := getClientOrErr(r, w, clients)
		if cl == nil {
			return
		}

		type Req struct {
			Idxs []int `json:"idxs"`
		}

		var p Req

		// Try to decode the request body into the struct. If there is an error,
		// respond to the client with the error message and a 400 status code.
		err := decodeJSONBody(r, &p, 8<<20)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		msgs := clients.PeekLog(p.Idxs)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(msgs)

	}
}
