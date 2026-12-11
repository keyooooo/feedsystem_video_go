package http

import (
	"context"
	"feedsystem_video_go/internal/account"
	"feedsystem_video_go/internal/auth"
	"feedsystem_video_go/internal/config"
	"feedsystem_video_go/internal/feed"
	"feedsystem_video_go/internal/message"
	"feedsystem_video_go/internal/middleware/jwt"
	"feedsystem_video_go/internal/middleware/rabbitmq"
	"feedsystem_video_go/internal/middleware/ratelimit"
	rediscache "feedsystem_video_go/internal/middleware/redis"
	"feedsystem_video_go/internal/moderation"
	"feedsystem_video_go/internal/search"
	"feedsystem_video_go/internal/social"
	"feedsystem_video_go/internal/upload"
	"feedsystem_video_go/internal/video"
	"feedsystem_video_go/internal/worker"
	"log"
	"reflect"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type routerConfig struct {
	searchEngine search.SearchEngine
}

// RouterOption configures optional dependencies on SetRouter while keeping existing callers compatible.
type RouterOption func(*routerConfig)

// WithSearchClient injects an optional Elasticsearch search engine (defaults to MySQL fallback when nil).
func WithSearchClient(engine search.SearchEngine) RouterOption {
	return func(rc *routerConfig) {
		if engine == nil {
			return
		}
		v := reflect.ValueOf(engine)
		if v.Kind() == reflect.Ptr && v.IsNil() {
			return
		}
		rc.searchEngine = engine
	}
}

func SetRouter(db *gorm.DB, cache *rediscache.Client, rmq *rabbitmq.RabbitMQ, uploads *upload.Service, opts ...RouterOption) *gin.Engine {
	var rc routerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&rc)
		}
	}
	r := gin.New()
	r.Use(gin.LoggerWithFormatter(func(p gin.LogFormatterParams) string {
		return p.TimeStamp.Format(time.RFC3339) + " " + p.Method + " " + p.Request.URL.EscapedPath() + " " + strconv.Itoa(p.StatusCode) + " " + p.Latency.String() + "\n"
	}), gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, _ any) {
		log.Printf("HTTP handler panic: %s %s", c.Request.Method, c.Request.URL.EscapedPath())
		c.AbortWithStatus(500)
	}))
	if err := r.SetTrustedProxies(nil); err != nil {
		log.Printf("SetTrustedProxies failed: %v", err)
	}
	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})
	r.Static("/static", "./.run/uploads")
	limit := ratelimit.Limit
	if config.IsProduction() {
		limit = ratelimit.LimitStrict
	}
	loginLimiter := limit(cache, "account_login", 10, time.Minute, ratelimit.KeyByIP)
	registerLimiter := limit(cache, "account_register", 5, time.Hour, ratelimit.KeyByIP)
	refreshLimiter := limit(cache, "account_refresh", 30, time.Minute, ratelimit.KeyByIP)
	messageLimiter := limit(cache, "message_write", 30, time.Minute, ratelimit.KeyByAccount)

	likeLimiter := limit(cache, "like_write", 30, time.Minute, ratelimit.KeyByAccount)
	commentLikeLimiter := limit(cache, "comment_like_write", 30, time.Minute, ratelimit.KeyByAccount)
	commentLimiter := limit(cache, "comment_write", 10, time.Minute, ratelimit.KeyByAccount)
	socialLimiter := limit(cache, "social_write", 20, time.Minute, ratelimit.KeyByAccount)
	searchLimiter := limit(cache, "search_videos", 60, time.Minute, ratelimit.KeyByIP)

	// account
	accountRepository := account.NewAccountRepository(db)
	moderation.RegisterReports(r.Group("/report", jwt.JWTAuth(accountRepository, cache)), db, limit(cache, "report_write", 10, time.Minute, ratelimit.KeyByAccount))
	moderation.RegisterReview(r.Group("/moderation", jwt.JWTAuth(accountRepository, cache)), db, cache)
	r.POST("/comment/reveal", jwt.SoftJWTAuth(accountRepository, cache), moderation.RevealComment(db))
	accountService := account.NewAccountService(accountRepository, cache)
	accountHandler := account.NewAccountHandler(accountService)
	secureSessions := auth.CookieOrigin() != ""
	accountGroup := r.Group("/account")
	{
		accountGroup.POST("/register", registerLimiter, accountHandler.CreateAccount)
		accountGroup.POST("/login", loginLimiter, accountHandler.Login)
		accountGroup.POST("/changePassword", accountHandler.ChangePassword)
		accountGroup.POST("/findByID", accountHandler.FindByID)
		accountGroup.POST("/findByUsername", accountHandler.FindByUsername)
		accountGroup.POST("/refresh", refreshLimiter, accountHandler.Refresh)
		if secureSessions {
			accountGroup.POST("/logout", accountHandler.LogoutCookie)
		}
	}
	protectedAccountGroup := accountGroup.Group("")
	protectedAccountGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		if !secureSessions {
			protectedAccountGroup.POST("/logout", accountHandler.Logout)
		}
		protectedAccountGroup.POST("/rename", accountHandler.Rename)
		if uploads == nil {
			protectedAccountGroup.POST("/uploadAvatar", accountHandler.UploadAvatar)
			protectedAccountGroup.POST("/updateProfile", accountHandler.UpdateProfile)
		} else {
			uploadHandler := upload.NewHandler(uploads, cache)
			protectedAccountGroup.POST("/applyAvatar", uploadHandler.ApplyAvatar)
			protectedAccountGroup.POST("/updateProfile", uploadHandler.UpdateBio)
		}
	}
	// video
	videoRepository := video.NewVideoRepository(db)
	popularityMQ, err := rabbitmq.NewPopularityMQ(rmq)
	if err != nil {
		log.Printf("PopularityMQ init failed (mq disabled): %v", err)
		popularityMQ = nil
	}
	videoService := video.NewVideoService(videoRepository, cache, popularityMQ)
	videoHandler := video.NewVideoHandler(videoService, accountService)
	chunkHandler := video.NewChunkUploadHandler(cache)
	videoGroup := r.Group("/video")
	{
		videoGroup.POST("/listByAuthorID", jwt.SoftJWTAuth(accountRepository, cache), videoHandler.ListByAuthorID)
		videoGroup.POST("/getDetail", videoHandler.GetDetail)
	}
	protectedVideoGroup := videoGroup.Group("")
	protectedVideoGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		if uploads == nil {
			protectedVideoGroup.POST("/uploadVideo", videoHandler.UploadVideo)
			protectedVideoGroup.POST("/uploadCover", videoHandler.UploadCover)
			protectedVideoGroup.POST("/publish", videoHandler.PublishVideo)
			protectedVideoGroup.POST("/chunk/init", chunkHandler.InitChunkUpload)
			protectedVideoGroup.POST("/chunk/upload", chunkHandler.UploadChunk)
			protectedVideoGroup.POST("/chunk/status", chunkHandler.ChunkStatus)
			protectedVideoGroup.POST("/chunk/complete", chunkHandler.CompleteChunkUpload)
		} else {
			protectedVideoGroup.POST("/publish", video.PublishAssets(uploads))
			uploadHandler := upload.NewHandler(uploads, cache)
			uploadHandler.Register(r.Group("/uploads", jwt.JWTAuth(accountRepository, cache)))
			r.GET("/media/assets/:id", uploadHandler.Media)
			r.HEAD("/media/assets/:id", uploadHandler.Media)
		}
	}
	// like
	likeMQ, err := rabbitmq.NewLikeMQ(rmq)
	if err != nil {
		log.Printf("LikeMQ init failed (mq disabled): %v", err)
		likeMQ = nil
	}
	likeRepository := video.NewLikeRepository(db)
	likeService := video.NewLikeService(likeRepository, videoRepository, cache, likeMQ, popularityMQ)
	likeHandler := video.NewLikeHandler(likeService)
	likeGroup := r.Group("/like")
	protectedLikeGroup := likeGroup.Group("")
	protectedLikeGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		protectedLikeGroup.POST("/like", likeLimiter, likeHandler.Like)
		protectedLikeGroup.POST("/unlike", likeLimiter, likeHandler.Unlike)
		protectedLikeGroup.POST("/isLiked", likeHandler.IsLiked)
		protectedLikeGroup.POST("/listMyLikedVideos", likeHandler.ListMyLikedVideos)
	}
	// comment
	commentRepository := video.NewCommentRepository(db)
	commentMQ, err := rabbitmq.NewCommentMQ(rmq)
	if err != nil {
		log.Printf("CommentMQ init failed (mq disabled): %v", err)
		commentMQ = nil
	}
	commentService := video.NewCommentService(commentRepository, videoRepository, cache, commentMQ, popularityMQ)
	commentHandler := video.NewCommentHandler(commentService, accountService)
	commentGroup := r.Group("/comment")
	{
		commentGroup.POST("/listAll", commentHandler.GetAllComments)
		commentGroup.POST("/listThreads", jwt.SoftJWTAuth(accountRepository, cache), commentHandler.ListThreads)
		commentGroup.POST("/listReplies", jwt.SoftJWTAuth(accountRepository, cache), commentHandler.ListReplies)
	}
	protectedCommentGroup := commentGroup.Group("")
	protectedCommentGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		protectedCommentGroup.POST("/publish", commentLimiter, commentHandler.PublishComment)
		protectedCommentGroup.POST("/delete", commentLimiter, commentHandler.DeleteComment)
		protectedCommentGroup.POST("/setLike", commentLikeLimiter, commentHandler.SetLike)
	}
	// social
	socialMQ, err := rabbitmq.NewSocialMQ(rmq)
	if err != nil {
		log.Printf("SocialMQ init failed (mq disabled): %v", err)
		socialMQ = nil
	}
	socialRepository := social.NewSocialRepository(db)
	socialService := social.NewSocialService(socialRepository, accountRepository, socialMQ, cache)
	socialHandler := social.NewSocialHandler(socialService)
	socialGroup := r.Group("/social")
	protectedSocialGroup := socialGroup.Group("")
	protectedSocialGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		protectedSocialGroup.POST("/follow", socialLimiter, socialHandler.Follow)
		protectedSocialGroup.POST("/unfollow", socialLimiter, socialHandler.Unfollow)
		protectedSocialGroup.POST("/getAllFollowers", socialHandler.GetAllFollowers)
		protectedSocialGroup.POST("/getAllVloggers", socialHandler.GetAllVloggers)
		protectedSocialGroup.POST("/getCounts", socialHandler.GetCounts)
	}

	accountGroup.POST("/getProfile", func(c *gin.Context) {
		var req account.GetProfileRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		if req.AccountID == 0 {
			c.JSON(400, gin.H{"error": "account_id is required"})
			return
		}
		acc, err := accountService.FindByID(c.Request.Context(), req.AccountID)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		videoCount, _ := videoRepository.CountByAuthor(c.Request.Context(), req.AccountID)
		totalLikes, _ := videoRepository.TotalLikesByAuthor(c.Request.Context(), req.AccountID)
		followerCount, _ := socialRepository.CountFollowers(c.Request.Context(), req.AccountID)
		vloggerCount, _ := socialRepository.CountVloggers(c.Request.Context(), req.AccountID)

		c.JSON(200, account.GetProfileResponse{
			Account:    account.FindByIDResponse{ID: acc.ID, Username: acc.Username, AvatarURL: acc.AvatarURL, Bio: acc.Bio},
			VideoCount: videoCount, TotalLikes: totalLikes,
			FollowerCount: followerCount, VloggerCount: vloggerCount,
		})
	})
	// feed
	feedRepository := feed.NewFeedRepository(db)
	feedService := feed.NewFeedService(feedRepository, likeRepository, cache)
	feedHandler := feed.NewFeedHandler(feedService)
	feedGroup := r.Group("/feed")
	feedGroup.Use(jwt.SoftJWTAuth(accountRepository, cache))
	{
		feedGroup.POST("/listLatest", feedHandler.ListLatest)
		feedGroup.POST("/listLikesCount", feedHandler.ListLikesCount)
		feedGroup.POST("/listByPopularity", feedHandler.ListByPopularity)
		feedGroup.POST("/listByTag", feedHandler.ListByTag)
	}
	protectedFeedGroup := feedGroup.Group("")
	protectedFeedGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		protectedFeedGroup.POST("/listByFollowing", feedHandler.ListByFollowing)
	}
	// search
	searchRepo := search.NewRepository(db)
	searchService := search.NewService(rc.searchEngine, searchRepo, likeRepository)
	searchHandler := search.NewHandler(searchService)
	searchGroup := r.Group("/search")
	{
		searchGroup.POST("/videos", searchLimiter, jwt.SoftJWTAuth(accountRepository, cache), searchHandler.SearchVideos)
	}
	// message
	messageRepo := message.NewRepository(db)
	messageService := message.NewService(messageRepo)
	messageHandler := message.NewHandler(messageService)
	messageGroup := r.Group("/message")
	protectedMessageGroup := messageGroup.Group("")
	protectedMessageGroup.Use(jwt.JWTAuth(accountRepository, cache))
	{
		protectedMessageGroup.POST("/send", messageLimiter, messageHandler.Send)
		protectedMessageGroup.POST("/list", messageHandler.List)
	}
	//worker
	timelineMQ, err := rabbitmq.NewTimelineMQ(rmq)
	if err != nil {
		log.Printf("timelineMQ init failed (mq disabled): %v", err)
		timelineMQ = nil
	}
	worker.StartOutboxPoller(db, timelineMQ)
	worker.StartConsumer(timelineMQ, "video.timeline.update.queue", cache, rmq)

	// SSE notification
	if rmq != nil {
		if notifCh, err := rmq.NewChannel(); err == nil {
			if err := rabbitmq.DeclareTopic(notifCh, "like.events", "notification.like", "like.like"); err != nil {
				log.Printf("notification like topic init failed: %v", err)
			}
			if err := rabbitmq.DeclareTopic(notifCh, "comment.events", "notification.comment", "comment.publish"); err != nil {
				log.Printf("notification comment topic init failed: %v", err)
			}
			if err := rabbitmq.DeclareTopic(notifCh, "social.events", "notification.social", "social.follow"); err != nil {
				log.Printf("notification social topic init failed: %v", err)
			}
			notifCh.Close()
		}
	}
	sseHub := worker.NewSSEHub(db)
	notifGroup := r.Group("/notification")
	if secureSessions {
		notifGroup.Use(jwt.JWTAuth(accountRepository, cache))
	} else {
		notifGroup.Use(sseHub.SSERequireAuth())
	}
	sseHub.RegisterRoutes(r, notifGroup)

	go func() {
		if rmq != nil {
			hub := sseHub
			ctx := context.Background()
			// 每个 notification worker 独立 Channel + 自动重连
			for _, q := range []string{"notification.like", "notification.comment", "notification.social"} {
				go func(queue string) {
					for {
						ch, err := rmq.NewChannel()
						if err != nil {
							log.Printf("notification-%s: 创建 Channel 失败: %v, 5秒后重试", queue, err)
							time.Sleep(5 * time.Second)
							continue
						}
						w := worker.NewNotificationWorker(ch, db, queue, hub)
						if err := w.Run(ctx); err != nil {
							log.Printf("notification-%s: %v, 5秒后重连...", queue, err)
						}
						ch.Close()
						time.Sleep(5 * time.Second)
					}
				}(q)
			}
		} else {
			log.Printf("Notification SSE disabled (MQ not available)")
		}
	}()

	return r
}
