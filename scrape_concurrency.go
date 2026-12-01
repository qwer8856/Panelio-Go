package main

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"time"
)

type scrapeWork struct {
	id, revision, providerID    int64
	filename, libraryType, kind string
	logPath                     string
	guess                       mediaGuess
	document                    metadataDocument
	episode                     []byte
	err                         error
}

// Short leases bound all processes for the same server without holding a database
// connection during provider calls. Item deadlines are shorter than the lease.
func (api *mediaAPI) acquireScrapeSlot(ctx context.Context, limit int) (func(), error) {
	token := randomID()
	for {
		var slot int
		err := api.db.QueryRow(ctx, `INSERT INTO panelio_media.scrape_slots(server_id,slot,owner_token,lease_until)
   SELECT $1,n,$3,clock_timestamp()+interval '120 seconds' FROM generate_series(1,$2::integer) n
   WHERE NOT EXISTS(SELECT 1 FROM panelio_media.scrape_slots s WHERE s.server_id=$1 AND s.slot=n AND s.lease_until>clock_timestamp())
   ORDER BY n LIMIT 1 ON CONFLICT(server_id,slot) DO UPDATE SET owner_token=EXCLUDED.owner_token,lease_until=EXCLUDED.lease_until
   WHERE scrape_slots.lease_until<=clock_timestamp() RETURNING slot`, api.serverID, limit, token).Scan(&slot)
		if err == nil {
			return func() {
				release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				_, _ = api.db.Exec(release, `DELETE FROM panelio_media.scrape_slots WHERE server_id=$1 AND slot=$2 AND owner_token=$3`, api.serverID, slot, token)
			}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (api *mediaAPI) computeScrape(parent context.Context, job *catalogJob, item *scrapeWork, limit int) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	var logErr error
	item.logPath, logErr = api.scrapeLogPath(ctx, job, item)
	if logErr != nil {
		item.err = logErr
		return
	}
	defer func() {
		if item.err != nil {
			logCtx, stop := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
			defer stop()
			_ = api.scrapeActivity(logCtx, job, item, "failed", "failed", "", scrapeErrorCode(item.err))
		}
	}()
	ctx = context.WithValue(ctx, scrapeObserverKey{}, scrapeObserver(func(phase, provider, code string) error {
		return api.scrapeActivity(ctx, job, item, "running", phase, provider, code)
	}))
	if item.err = api.scrapeActivity(ctx, job, item, "queued", "waiting", "", ""); item.err != nil {
		return
	}
	release, err := api.acquireScrapeSlot(ctx, limit)
	if err != nil {
		item.err = err
		return
	}
	defer release()
	var owned bool
	err = api.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp())`, api.serverID, job.ID, job.Owner).Scan(&owned)
	if err != nil {
		item.err = err
		return
	}
	if !owned {
		item.err = errors.New("catalog ownership lost")
		return
	}
	if item.err = observeScrape(ctx, "identifying", "", ""); item.err != nil {
		return
	}
	item.guess = guessMedia(item.filename)
	item.kind, item.providerID = item.guess.Type, job.Payload.TMDBID
	if job.Payload.ItemID > 0 {
		item.kind = job.Payload.MediaType
		item.guess.Season = job.Payload.Season
		item.guess.Episode = job.Payload.Episode
		item.revision = job.Payload.Revision
		if item.err = observeScrape(ctx, "loading", "tmdb", ""); item.err != nil {
			return
		}
		item.document, item.err = api.loadMetadata(ctx, item.kind, item.providerID)
		if item.err == nil && item.kind == "tv" && item.guess.Season != nil && item.guess.Episode != nil {
			item.episode, item.err = api.loadEpisode(ctx, item.providerID, *item.guess.Season, *item.guess.Episode)
		}
		if item.err == nil {
			item.err = observeScrape(ctx, "saving", "tmdb", "")
		}
		return
	}
	providers := job.Payload.Providers
	if len(providers) == 0 {
		providers = []string{"tmdb"}
	}
	var matched *providerMatch
	item.guess, matched, item.err = api.autoMetadata(ctx, item.id, item.filename, item.libraryType, providers)
	if matched != nil {
		item.kind, item.providerID, item.document, item.episode = matched.Kind, matched.ID, matched.Document, matched.Episode
	}
	if item.err == nil {
		item.err = observeScrape(ctx, "saving", item.document.Source, "")
	}
}
