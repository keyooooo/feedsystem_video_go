export type MessageResponse = { message: string }

export type DirectMessage = {
  id: number
  from_id: number
  to_id: number
  content: string
  is_read: boolean
  created_at: string
}

export type ListMessagesResponse = {
  messages: DirectMessage[]
}

export type TokenResponse = { token: string; refresh_token?: string; account_id?: number; username?: string }

export type Account = {
  id: number
  username: string
  avatar_url?: string
  bio?: string
}

export type Video = {
  id: number
  author_id: number
  username: string
  title: string
  description?: string
  play_url: string
  cover_url: string
  create_time: string
  likes_count: number
  is_liked?: boolean
}

export type Comment = {
  moderation_folded?: boolean
  id: number
  username: string
  video_id: number
  author_id: number
  content: string
  created_at: string
}

export type CommentLikeState = {
  likes_count: number
  is_liked: boolean
}

type CommentPresentation = CommentLikeState & { avatar_url?: string }

export type CommentThread = Comment & CommentPresentation & {
  reply_count: number
  removed_at?: string
}

export type CommentReply = Comment & CommentPresentation & {
  root_comment_id: number
  reply_to_comment_id: number
  reply_to_username?: string
  reply_target_deleted: boolean
}

export type CommentPage<T> = {
  comments: T[]
  next_cursor: number
  total_count?: number
}

export type FeedAuthor = {
  id: number
  username: string
}

export type FeedVideoItem = {
  id: number
  author: FeedAuthor
  title: string
  description?: string
  play_url: string
  cover_url: string
  create_time: number
  likes_count: number
  is_liked: boolean
}

export type ListLatestResponse = {
  video_list: FeedVideoItem[]
  next_time: number
  has_more: boolean
}

export type ListLikesCountResponse = {
  video_list: FeedVideoItem[]
  next_likes_count_before?: number
  next_id_before?: number
  has_more: boolean
}

export type ListByPopularityResponse = {
  video_list: FeedVideoItem[]
  as_of: number
  next_offset: number
  has_more: boolean
  next_latest_popularity?: number
  next_latest_before?: string
  next_latest_id_before?: number
}

export type ListByFollowingResponse = {
  video_list: FeedVideoItem[]
  next_time: number
  has_more: boolean
}

export type IsLikedResponse = {
  is_liked: boolean
}

export type GetAllFollowersResponse = {
  followers: Account[]
}

export type GetAllVloggersResponse = {
  vloggers: Account[]
}

export type SearchSort = 'relevance' | 'latest' | 'hottest'

export type HighlightSegment = {
  text: string
  matched: boolean
}

export type VideoHighlight = {
  title?: HighlightSegment[]
  description?: HighlightSegment[]
}

export type SearchVideoItem = {
  id: number
  author: FeedAuthor
  title: string
  description?: string
  play_url: string
  cover_url: string
  create_time: number
  likes_count: number
  popularity: number
  is_liked: boolean
  tags: string[]
  highlight?: VideoHighlight
}

export type TagFacet = {
  name: string
  count: number
}

export type SearchVideosRequest = {
  query?: string
  tag?: string
  author_id?: number
  sort?: SearchSort
  limit?: number
  cursor?: string
}

export type SearchVideosResponse = {
  items: SearchVideoItem[]
  total: number
  has_more: boolean
  next_cursor?: string
  facets: {
    tags: TagFacet[]
  }
  engine: 'elasticsearch' | 'mysql'
  degraded: boolean
}
