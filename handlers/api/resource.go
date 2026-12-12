package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	ra "github.com/webtor-io/rest-api/services"
	restapi "github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/libapi"
	"github.com/webtor-io/web-ui/services/private_torrent"
)

// maxResourceBody bounds a POST /resource body. A .torrent is metadata, not
// content — anything past a few MB is not one, and reading it into memory to
// find that out is what we are avoiding.
const maxResourceBody = 8 << 20

// postResource godoc
//
//	@Summary		Store a resource
//	@Description	Takes a `.torrent` file or a magnet URI in the request body and puts it in the store, returning the
//	@Description	resource id (its infohash) that every other endpoint takes. A magnet is resolved against the
//	@Description	BitTorrent network first, which can take minutes for a torrent nobody is seeding.
//	@Description
//	@Description	Where links are enabled on the server, the body may also be the `http://` or `https://` address of a
//	@Description	page or of a `.torrent`: the server reads it and opens the torrent. A page with several torrents,
//	@Description	or a post with several videos, answers 422 `link_several` with `candidates` (`name`, `size`,
//	@Description	`infohash`, `pick`, and a video's `duration` in seconds); send the same body again with `pick` set to
//	@Description	the candidate's `pick`.
//	@Description
//	@Description	A resource opened from a link to a media file or to a video of a post carries `link`: `kind` (`direct`
//	@Description	or `clip`), `host` (the source's host — for a video, the post's site — never an address), `fp` and `fph`
//	@Description	(64-hex fingerprints of its edges, bare and bound to the host), `secure` (the source is https), `strong`
//	@Description	(a strong validator). The body `link:<id>` opens the version the source serves now.
//	@Description
//	@Description	Storing does **not** add the torrent to your library — `POST /library` does, and takes the id this
//	@Description	returns.
//	@Description
//	@Description	Identical in shape to rest-api's `POST /resource/`.
//	@Tags			resource
//	@Accept			*/*
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource	body		string	true	"Raw .torrent bytes, a magnet URI, or the http(s) address of a page or a .torrent"	example(magnet:?xt=urn:btih:08ada5a7a6183aae1e09d831df6748d566095a10)
//	@Param			pick		query		string	false	"`pick` of one of the candidates of a 422 link_several: a torrent's infohash or a clip's number 0–19; send the same body"
//	@Success		200			{object}	services.ResourceResponse
//	@Failure		400			{object}	libapi.ErrorResponse	"Bad request; `pick` that is neither a 40-hex infohash nor a clip's number 0–19"
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		403			{object}	libapi.ErrorResponse	"A private torrent you may not use: code `private_torrent` (`reason`: `sign_in`, `no_record` or `token_in_query`), `private_torrent_file` (its .torrent is never served) or `private_unavailable`; links are switched off on this server (`link_door`); or the plan does not allow it (`forbidden`)"
//	@Failure		404			{object}	libapi.ErrorResponse	"The torrent could not be fetched"
//	@Failure		408			{object}	libapi.ErrorResponse	"A magnet took too long to resolve"
//	@Failure		422			{object}	libapi.ErrorResponse	"A private torrent refused on upload: code `private_needs_account`, `private_no_tracker`, `private_too_many_trackers`, `private_magnet` (a magnet without a tracker: upload its .torrent file or use a magnet that includes the tracker), `private_tracker_refused` (`reason`: `key`, `account`, `unregistered`, `client` or `other`) or `private_unavailable`. A link: `link_none`, `link_listing`, `link_several` (with `candidates`; repeat the body with `pick`), `link_protected`, `link_refused`, `link_timeout`, `link_local`, `link_file`, `link_cloud`, `link_platform` or `link_signed`; a video of a post: `link_clip_unavailable`, `link_clip_noformat`, `link_clip_broken`, `link_clip_none` (no video in the post can be opened), `link_clip_private` (a post of a private channel or group)"
//	@Failure		503			{object}	libapi.ErrorResponse	"A private torrent could not be checked now: code `private_verify_unavailable` (the `Retry-After` header says when to try again) or `store_outdated`"
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait; for a link `link_rate` or `link_busy`"
//	@Router			/resource [post]
func (s *Handler) postResource(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxResourceBody+1))
	if err != nil {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "failed to read the request body", err))
		return
	}
	if len(body) == 0 {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
			"the body must be a .torrent file, a magnet uri or a link", nil))
		return
	}
	if len(body) > maxResourceBody {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "the body is too large for a torrent", nil))
		return
	}
	private_torrent.LogUpload(body, auth.GetUserFromContext(c), "api")
	pick := ""
	if q, ok := c.GetQuery("pick"); ok {
		if pick, ok = common.PickHash(q); !ok {
			s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
				"pick must be an infohash or the number of a clip", nil))
			return
		}
	}
	res, aerr := s.api.StoreResourceWithLink(c.Request.Context(), restapi.GetClaimsFromContext(c), body, pick)
	if aerr != nil {
		e := upstreamError(aerr, "failed to store the resource")
		// The body's first 8 bytes say whether it is a link: no copy of an
		// 8 MiB .torrent.
		if b := bytes.TrimSpace(body); common.IsHTTPLink(string(b[:min(len(b), len("https://"))])) {
			// rest-api's text may quote the link it was sent: the log and
			// the answer carry its status and code instead (docs/api.md, Links).
			e.Err = errors.New(restapi.LinkFailure(aerr))
			if errors.As(aerr, new(*restapi.PrivateError)) {
				e.Message = "failed to store the resource by link"
			}
		}
		s.abort(c, e)
		return
	}
	if res == nil {
		// nil here means upstream answered 404 — the client turns that into a
		// zero value, not an error. For a store request that is "we could not
		// get this torrent"; a genuine fetch timeout arrives through the error
		// path above as 408.
		s.abort(c, notFound("could not fetch this torrent from the BitTorrent network"))
		return
	}
	c.PureJSON(http.StatusOK, res)
}

// getResource godoc
//
//	@Summary		Get a resource
//	@Description	Name, size, file count and magnet URI of a stored resource. Single-file torrents also carry the
//	@Description	file itself, so the common case needs no `/list` round-trip.
//	@Description
//	@Description	A resource opened from a link to a media file or to a video of a post carries `link`: `kind` (`direct`
//	@Description	or `clip`), `host` (the source's host — for a video, the post's site — never an address), `fp` and `fph`
//	@Description	(64-hex fingerprints of its edges, bare and bound to the host), `secure` (the source is https), `strong`
//	@Description	(a strong validator). The body `link:<id>` opens the version the source serves now.
//	@Description
//	@Description	Appending `.torrent` to the id returns the torrent file instead
//	@Description	(`GET /resource/{resource_id}.torrent`, `application/x-bittorrent`) — same convention as rest-api.
//	@Tags			resource
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource_id	path		string	true	"Infohash, optionally suffixed with .torrent"	example(08ada5a7a6183aae1e09d831df6748d566095a10)
//	@Success		200			{object}	services.ResourceResponse
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		403			{object}	libapi.ErrorResponse	"A private torrent you may not use: code `private_torrent` (`reason`: `sign_in`, `no_record` or `token_in_query`), `private_torrent_file` (its .torrent is never served) or `private_unavailable`; or the plan does not allow it (`forbidden`)"
//	@Failure		404			{object}	libapi.ErrorResponse
//	@Failure		422			{object}	libapi.ErrorResponse	"A private torrent refused on upload: code `private_needs_account`, `private_no_tracker`, `private_too_many_trackers`, `private_magnet` (a magnet without a tracker: upload its .torrent file or use a magnet that includes the tracker), `private_tracker_refused` (`reason`: `key`, `account`, `unregistered`, `client` or `other`) or `private_unavailable`"
//	@Failure		503			{object}	libapi.ErrorResponse	"A private torrent could not be checked now: code `private_verify_unavailable` (the `Retry-After` header says when to try again) or `store_outdated`"
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/resource/{resource_id} [get]
func (s *Handler) getResource(c *gin.Context) {
	id := normalizeResourceID(c.Param("resource_id"))
	// rest-api routes the torrent download off the same path, and a client
	// that learned the convention there must find it here too.
	if strings.HasSuffix(id, ".torrent") {
		s.getResourceTorrent(c, strings.TrimSuffix(id, ".torrent"))
		return
	}
	res, err := s.api.GetResourceWithLink(c.Request.Context(), restapi.GetClaimsFromContext(c), id)
	if err != nil {
		s.abort(c, upstreamError(err, "failed to get the resource"))
		return
	}
	if res == nil {
		s.abort(c, notFound("no such resource"))
		return
	}
	c.PureJSON(http.StatusOK, res)
}

func (s *Handler) getResourceTorrent(c *gin.Context, id string) {
	t, err := s.api.GetTorrentCached(c.Request.Context(), restapi.GetClaimsFromContext(c), id)
	if err != nil {
		s.abort(c, upstreamError(err, "failed to get the torrent"))
		return
	}
	if len(t) == 0 {
		s.abort(c, notFound("no such resource"))
		return
	}
	c.Data(http.StatusOK, "application/x-bittorrent", t)
}

// listResource godoc
//
//	@Summary		List resource contents
//	@Description	Files and directories of a resource. The `id` of each item is what `/export` takes.
//	@Description
//	@Description	`output=tree` lists one directory level at a time (use `path` to descend); `output=list` returns the
//	@Description	flat file list. Identical in shape to rest-api's `/resource/{id}/list`, including the `items` /
//	@Description	`items_count` envelope.
//	@Tags			list
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource_id	path		string	true	"Infohash"	example(08ada5a7a6183aae1e09d831df6748d566095a10)
//	@Param			path		query		string	false	"Directory to list (with output=tree)"	default(/)
//	@Param			limit		query		int		false	"Page size"								default(10)
//	@Param			offset		query		int		false	"Page offset"
//	@Param			output		query		string	false	"Listing shape"							Enums(list, tree)	default(list)
//	@Param			sort		query		string	false	"Sort order"							Enums(name, size)	default(name)
//	@Success		200			{object}	services.ListResponse
//	@Failure		400			{object}	libapi.ErrorResponse
//	@Failure		401			{object}	libapi.ErrorResponse
//	@Failure		402			{object}	libapi.ErrorResponse
//	@Failure		403			{object}	libapi.ErrorResponse	"A private torrent you may not use: code `private_torrent` (`reason`: `sign_in`, `no_record` or `token_in_query`), `private_torrent_file` (its .torrent is never served) or `private_unavailable`; or the plan does not allow it (`forbidden`)"
//	@Failure		404			{object}	libapi.ErrorResponse
//	@Failure		422			{object}	libapi.ErrorResponse	"A private torrent refused on upload: code `private_needs_account`, `private_no_tracker`, `private_too_many_trackers`, `private_magnet` (a magnet without a tracker: upload its .torrent file or use a magnet that includes the tracker), `private_tracker_refused` (`reason`: `key`, `account`, `unregistered`, `client` or `other`) or `private_unavailable`"
//	@Failure		503			{object}	libapi.ErrorResponse	"A private torrent could not be checked now: code `private_verify_unavailable` (the `Retry-After` header says when to try again) or `store_outdated`"
//	@Failure		429			{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/resource/{resource_id}/list [get]
func (s *Handler) listResource(c *gin.Context) {
	args := &restapi.ListResourceContentArgs{
		Path: c.Query("path"),
		Sort: c.Query("sort"),
	}
	switch out := c.Query("output"); out {
	case "":
	case string(restapi.OutputList), string(restapi.OutputTree):
		args.Output = restapi.ListResourceContentOutputType(out)
	default:
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "output must be list or tree", nil))
		return
	}
	limit, err := uintQuery(c, "limit")
	if err != nil {
		s.abort(c, err)
		return
	}
	offset, err := uintQuery(c, "offset")
	if err != nil {
		s.abort(c, err)
		return
	}
	args.Limit, args.Offset = limit, offset

	id := normalizeResourceID(c.Param("resource_id"))
	claims := restapi.GetClaimsFromContext(c)
	res, aerr := s.api.ListResourceContent(c.Request.Context(), claims, id, args)
	if aerr != nil {
		s.abort(c, upstreamError(aerr, "failed to list the resource"))
		return
	}
	if res == nil {
		s.abort(c, notFound("no such resource"))
		return
	}
	// A resource that does not exist reaches us as an *empty listing*, not as
	// an error: the client turns upstream's 404 into a zero value. Answering
	// 200 with an empty `items` for a typo'd infohash would be
	// indistinguishable from an empty directory, so confirm the resource is
	// real before saying so. The check runs only on the empty path, so the
	// common case pays nothing; an unknown hash costs one more GET (a miss is
	// not cached).
	if res.Count == 0 && len(res.Items) == 0 {
		r, rerr := s.api.GetResourceCached(c.Request.Context(), claims, id)
		if rerr != nil {
			s.abort(c, upstreamError(rerr, "failed to list the resource"))
			return
		}
		if r == nil {
			s.abort(c, notFound("no such resource"))
			return
		}
	}
	c.PureJSON(http.StatusOK, res)
}

// exportResource godoc
//
//	@Summary		Export a file
//	@Description	Returns the URLs a file is served from: `download` for the bytes, `stream` for the player sources
//	@Description	and subtitle tracks, plus the auxiliary outputs. Same shape as rest-api's
//	@Description	`/resource/{id}/export/{content_id}`.
//	@Description
//	@Description	`content_id` is either the `id` from `/list` or the file's index in the torrent's natural order.
//	@Description	Exporting a directory produces an archive URL — `archive-format` picks zip or tar, and `paths`
//	@Description	limits it to a selection.
//	@Description
//	@Description	**The URLs carry their own authorization and are short-lived.** Resolve them when you are about to
//	@Description	use them; do not store them.
//	@Tags			export
//	@Produce		json
//	@Security		BearerAuth
//	@Param			resource_id		path		string		true	"Infohash"		example(08ada5a7a6183aae1e09d831df6748d566095a10)
//	@Param			content_id		path		string		true	"File id from /list, or its index"	example(ca2453df3e7691c28934eebed5a253ee0aabd29f)
//	@Param			types			query		string		false	"Comma-separated list of exports to return; omitted means all. rest-api's parameter, same semantics: an export that does not apply is silently absent."	example(download,stream)
//	@Param			output			query		string		false	"Return exactly this one export; 404 when the file does not have it. Mutually exclusive with types."	Enums(download, stream, torrent_client_stat, subtitles, media_probe)
//	@Param			imdb-id			query		string		false	"IMDb id, used to match subtitles"
//	@Param			archive-format	query		string		false	"Archive format for directory exports"	Enums(zip, tar)	default(zip)
//	@Param			paths			query		[]string	false	"Limit a directory archive to these paths (repeatable)"
//	@Success		200				{object}	services.ExportResponse
//	@Failure		400				{object}	libapi.ErrorResponse
//	@Failure		401				{object}	libapi.ErrorResponse
//	@Failure		402				{object}	libapi.ErrorResponse
//	@Failure		403				{object}	libapi.ErrorResponse	"A private torrent you may not use: code `private_torrent` (`reason`: `sign_in`, `no_record` or `token_in_query`), `private_torrent_file` (its .torrent is never served) or `private_unavailable`; or the plan does not allow it (`forbidden`)"
//	@Failure		404				{object}	libapi.ErrorResponse
//	@Failure		422				{object}	libapi.ErrorResponse	"A private torrent refused on upload: code `private_needs_account`, `private_no_tracker`, `private_too_many_trackers`, `private_magnet` (a magnet without a tracker: upload its .torrent file or use a magnet that includes the tracker), `private_tracker_refused` (`reason`: `key`, `account`, `unregistered`, `client` or `other`) or `private_unavailable`"
//	@Failure		503				{object}	libapi.ErrorResponse	"A private torrent could not be checked now: code `private_verify_unavailable` (the `Retry-After` header says when to try again) or `store_outdated`"
//	@Failure		429				{object}	libapi.ErrorResponse	"Too many requests with this key — the `Retry-After` header says how long to wait"
//	@Router			/resource/{resource_id}/export/{content_id} [get]
func (s *Handler) exportResource(c *gin.Context) {
	format := c.Query("archive-format")
	switch format {
	case "", "zip", "tar":
	default:
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "archive-format must be zip or tar", nil))
		return
	}
	// Two selection parameters, one honest and one historical. `types` is
	// rest-api's own (CSV, absent exports silently omitted) and is what makes a
	// client portable between the two hosts; `output` predates the alignment
	// and stays because it answers a question `types` cannot — "give me exactly
	// this one, error if it is not there". Accepting both at once would need a
	// merged semantics neither contract defines.
	wantedTypes, terr := parseExportTypes(c.Query("types"))
	if terr != nil {
		s.abort(c, terr)
		return
	}
	if wantedTypes != nil && c.Query("output") != "" {
		s.abort(c, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, "use either types or output, not both", nil))
		return
	}
	res, err := s.api.ExportResourceContentWithArchiveFormat(
		c.Request.Context(), restapi.GetClaimsFromContext(c),
		normalizeResourceID(c.Param("resource_id")), normalizeResourceID(c.Param("content_id")),
		c.Query("imdb-id"), format, c.QueryArray("paths"),
	)
	if err != nil {
		s.abort(c, upstreamError(err, "failed to export the file"))
		return
	}
	if res == nil || len(res.ExportItems) == 0 {
		s.abort(c, notFound("no such resource or file"))
		return
	}
	// Both filters run here rather than upstream: the client we proxy through
	// always asks for the full set, and every export it can return is already
	// in hand by the time we get here.
	if wantedTypes != nil {
		filtered := make(map[string]ra.ExportItem, len(wantedTypes))
		for k, v := range res.ExportItems {
			if wantedTypes[k] {
				filtered[k] = v
			}
		}
		res = &ra.ExportResponse{Source: res.Source, ExportItems: filtered}
	}
	if out := c.Query("output"); out != "" {
		item, ok := res.ExportItems[out]
		if !ok {
			s.abort(c, notFound("this file has no \""+out+"\" export"))
			return
		}
		res = &ra.ExportResponse{Source: res.Source, ExportItems: map[string]ra.ExportItem{out: item}}
	}
	c.PureJSON(http.StatusOK, res)
}

// parseExportTypes parses rest-api's `types` CSV. nil means "not given" —
// distinct from an empty selection, which cannot be expressed (upstream treats
// an empty parameter as "all", and so does absence here). The valid set is
// ra.ExportTypes itself, so a type added upstream is accepted here without a
// change on this side.
func parseExportTypes(param string) (map[string]bool, *libapi.Error) {
	if param == "" {
		return nil, nil
	}
	wanted := make(map[string]bool)
	for _, k := range strings.Split(param, ",") {
		kk := strings.TrimSpace(k)
		valid := false
		for _, t := range ra.ExportTypes {
			if string(t) == kk {
				valid = true
				break
			}
		}
		if !valid {
			return nil, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
				"unknown export type \""+kk+"\"", nil)
		}
		wanted[kk] = true
	}
	return wanted, nil
}

// upstreamError turns a rest-api client failure into an API error.
//
// A refusal rest-api names with a code (a private torrent, its rate limit)
// arrives typed, as *restapi.PrivateError, and is passed on as rest-api sent
// it: status, code, reason, message and Retry-After. Its message is rest-api's
// own English text, which carries neither a URL nor a key.
//
// For everything else the client discards the upstream status and hands back a
// plain error carrying rest-api's message, so the message is the only signal
// left. Classifying it by substring is not elegant — but it is what rest-api's
// own error middleware does to pick that status in the first place
// (`services/web.go`), so matching the same substrings reproduces its decision
// rather than inventing a second, divergent one. The alternative, guessing 502
// for everything, would report "the torrent does not exist" as "webtor is
// broken".
func upstreamError(err error, message string) *libapi.Error {
	var pe *restapi.PrivateError
	if errors.As(err, &pe) {
		msg := pe.Message
		if msg == "" {
			msg = "private torrent refused"
		}
		return &libapi.Error{Status: pe.Status, Code: pe.Code, Message: msg, Reason: pe.Reason, Candidates: pe.Candidates, RetryAfter: pe.RetryAfter, Err: err}
	}
	e := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, restapi.ErrPrivateMagnet):
		// rest-api's 422 to a magnet without a tracker of a private torrent,
		// which the client keeps by identity. Passed on as it came, with a
		// code a client can act on -- send the .torrent or the tracker.
		return libapi.NewError(http.StatusUnprocessableEntity, libapi.CodePrivateMagnet,
			"private torrent: the magnet has no tracker, upload the .torrent file or use a magnet that includes the tracker", err)
	case strings.Contains(e, "forbidden"):
		return libapi.NewError(http.StatusForbidden, libapi.CodeForbidden,
			"your plan does not allow this operation on this resource", err)
	case strings.Contains(e, "not found"):
		return libapi.NewError(http.StatusNotFound, libapi.CodeNotFound, "no such resource", err)
	case strings.Contains(e, "failed to parse"):
		return libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest,
			"the request could not be parsed", err)
	case strings.Contains(e, "timeout"):
		return libapi.NewError(http.StatusRequestTimeout, libapi.CodeUpstreamTimeout,
			"the torrent could not be fetched in time — try again later", err)
	case strings.Contains(e, "deadline exceeded"):
		return libapi.NewError(http.StatusGatewayTimeout, libapi.CodeUpstreamTimeout,
			"an upstream service ran out of time — try again later", err)
	}
	return libapi.NewError(http.StatusBadGateway, libapi.CodeUpstream, message, err)
}

func notFound(message string) *libapi.Error {
	return libapi.NewError(http.StatusNotFound, libapi.CodeNotFound, message, nil)
}

// normalizeResourceID lower-cases an infohash. rest-api does the same on every
// path that takes one, so a client that upper-cases it would otherwise address
// the same torrent under two identities — one in the store and the library,
// another in the Vault — and a delete issued in the other case would miss.
func normalizeResourceID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// uintQuery reads a non-negative integer query parameter. A malformed one is a
// client bug, not a reason to silently fall back to a default: a typo'd
// `limit=1o` that quietly returns 10 items reads as "the API ignores me".
func uintQuery(c *gin.Context, name string) (uint, *libapi.Error) {
	v := c.Query(name)
	if v == "" {
		return 0, nil
	}
	i, err := strconv.Atoi(v)
	if err != nil || i < 0 {
		return 0, libapi.NewError(http.StatusBadRequest, libapi.CodeBadRequest, name+" must be a non-negative integer", err)
	}
	return uint(i), nil
}
