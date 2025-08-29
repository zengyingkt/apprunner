package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	kalshi_api_client "github.com/Kalshi-Trading/ktgo/kalshi_api"
	"github.com/Kalshi-Trading/ktgo/logging"
	"github.com/Kalshi-Trading/ktgo/shared/slack_util"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

type PositionResponse struct {
	Positions map[string]*kalshi_api_client.KTPosition `json:"positions"`
	Error     string                                   `json:"error,omitempty"`
}

type PositionRefreshResponse struct {
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// write a http based position server that handles position queries
// and returns the position for a given market ticker.
type PositionHttpServer struct {
	EnvFilePath     string
	Port            int
	KalshiWebsocket *kalshi_api_client.KalshiWebsocketV2

	logger *logging.Logger
}

func NewPositionHttpServer() *PositionHttpServer {
	logger, err := logging.NewDefaultLogger()
	if err != nil {
		// this should never happen, but if it does, we panic and send a slack alert.
		slack_util.SendSlackAlert(fmt.Sprintf("PositionServer: failed to create logger: %v. panic", err), os.Getenv("SLACK_ALERT_CHANNEL"))
		panic(err)
	}
	return &PositionHttpServer{
		logger: logger,
	}
}

func (server *PositionHttpServer) handlePositionQuery(c *gin.Context) {
	marketTickers := c.Param("marketTickers")
	if server.KalshiWebsocket == nil {
		server.logger.ErrorWithMsg("KalshiApiService is not initialized")
		c.JSON(500, PositionResponse{Error: "KalshiApiService not initialized"})
		return
	} else if server.KalshiWebsocket.IsAlive() == false {
		server.logger.ErrorWithMsg("Websocket connection is not alive")
		c.JSON(500, PositionResponse{Error: "Websocket connection is not alive"})
		return
	}
	positions := make(map[string]*kalshi_api_client.KTPosition)
	for _, marketTicker := range strings.Split(marketTickers, ",") {
		if pos := server.KalshiWebsocket.GetPosition(marketTicker); pos != nil {
			positions[marketTicker] = pos
		} else {
			positions[marketTicker] = &kalshi_api_client.KTPosition{
				MarketTicker: marketTicker,
			}
		}
	}
	c.JSON(200, PositionResponse{Positions: positions})
}

func (server *PositionHttpServer) handleRefreshPosition(c *gin.Context) {
	eventTicker := c.Param("eventTicker")
	if server.KalshiWebsocket == nil {
		c.JSON(500, PositionRefreshResponse{Error: "KalshiApiService not initialized"})
		return
	} else if server.KalshiWebsocket.IsAlive() == false {
		c.JSON(500, PositionRefreshResponse{Error: "Websocket connection is not alive"})
		return
	}
	if eventTicker == "" {
		c.JSON(400, PositionRefreshResponse{Error: "Event ticker is required"})
		return
	}
	if err := server.KalshiWebsocket.RefreshMarketPositionForEvent(eventTicker); err != nil {
		c.JSON(500, PositionRefreshResponse{Error: fmt.Sprintf("Failed to refresh positions for event %s: %v", eventTicker, err)})
		return
	}
	c.JSON(200, PositionRefreshResponse{
		Message: fmt.Sprintf("Positions refreshed for event %s", eventTicker),
	})
}

// create a http server that listens on a port and handles position queries
func (server *PositionHttpServer) Start() {
	gin.SetMode(gin.ReleaseMode) // Set Gin to release mode for production
	gin.DefaultWriter = io.Discard
	router := gin.Default()
	router.Use(func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.JSON(401, gin.H{"error": "Authorization header is required"})
			c.Abort()
			return
		}
		bearerAuth := os.Getenv("BEARER_AUTH")
		if authHeader != "Bearer "+bearerAuth {
			c.JSON(401, gin.H{"error": "Invalid Authorization token"})
			c.Abort()
			return
		}
	})
	router.GET("/position/:marketTickers", server.handlePositionQuery)
	router.POST("/refresh_position/:eventTicker", server.handleRefreshPosition)
	host := fmt.Sprintf(":%d", server.Port)
	log.Printf("Starting position server on %s\n", host)
	if err := router.Run(host); err != nil {
		server.logger.ErrorWithMsg(fmt.Sprintf("Failed to start position server: %v", err))
		return
	}
}

var positionHttpServer = NewPositionHttpServer()

func main() {
	if err := godotenv.Load(positionHttpServer.EnvFilePath); err != nil {
		err = fmt.Errorf("Error loading environment file: %v", err)
		log.Println(err)
		err = slack_util.SendSlackAlert(err.Error(), os.Getenv("SLACK_ALERT_CHANNEL"))
		if err != nil {
			log.Println(err)
		}
		return
	}
	kalshiWebsocket, err := kalshi_api_client.NewKalshiWebsocketV2(
		"wss://api.elections.kalshi.com/trade-api/ws/v2",
		positionHttpServer.logger,
	)
	if err != nil {
		err = fmt.Errorf("PositionServer: failed to create Kalshi websocket: %v", err)
		slack_util.SendSlackAlert(err.Error(), os.Getenv("SLACK_ALERT_CHANNEL"))
	}
	positionHttpServer.KalshiWebsocket = kalshiWebsocket
	go kalshiWebsocket.StartProcessingMessage(context.Background())
	positionHttpServer.Start()
}

func init() {
	flag.StringVar(&positionHttpServer.EnvFilePath, "env", positionHttpServer.EnvFilePath, "Path to the environment file")
	flag.IntVar(&positionHttpServer.Port, "port", 8080, "Port to run the position server on")
	flag.Parse()
}
