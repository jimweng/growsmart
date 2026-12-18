package video

import (
	"context"
	"errors"
	"fmt"
	"log"
)

// Pipeline finds, summarizes and classifies videos.
type Pipeline struct {
	Store      *Store
	Summarizer Summarizer
	Classifier Classifier
	Feed       func(ctx context.Context, channelID string) ([]FeedItem, error)
}

// Run scans all channels, then works through the queue. It returns every
// problem it met, but one bad video or feed does not stop the others.
func (p *Pipeline) Run(ctx context.Context, limit int) error {
	unlock, err := p.Store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	errs := []error{p.scan(ctx)}
	videos, err := p.Store.Due(ctx, limit)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	checked := false
	for _, v := range videos {
		if v.Status == "discovered" && !checked {
			if err := p.Summarizer.Check(ctx); err != nil {
				return errors.Join(append(errs, err)...)
			}
			checked = true
		}
		log.Printf("processing %s %s", v.YouTubeID, v.Title)
		if err := p.process(ctx, &v); err != nil {
			if ctx.Err() != nil { // interrupted, not the video's fault
				return errors.Join(append(errs, ctx.Err())...)
			}
			errs = append(errs, fmt.Errorf("%s: %w", v.YouTubeID, err), p.Store.Fail(ctx, v, err))
		}
	}
	return errors.Join(errs...)
}

func (p *Pipeline) scan(ctx context.Context) error {
	channels, err := p.Store.Channels(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range channels {
		items, err := p.Feed(ctx, c.YouTubeID)
		if err != nil {
			errs = append(errs, fmt.Errorf("feed of %s: %w", c.Name, err))
			continue
		}
		for _, i := range items {
			errs = append(errs, p.Store.Discover(ctx, c, i))
		}
	}
	return errors.Join(errs...)
}

// process updates v as it advances, so that Fail records the right step.
func (p *Pipeline) process(ctx context.Context, v *Video) error {
	if v.Status == "discovered" {
		md, err := p.Summarizer.Summarize(ctx, *v)
		if err != nil {
			return fmt.Errorf("summarize: %w", err)
		}
		if err := p.Store.SaveSummary(ctx, v.ID, md, p.Summarizer.Model()); err != nil {
			return err
		}
		v.Status, v.Attempts = "summarized", 0
	}
	id, md, err := p.Store.UnclassifiedSummary(ctx, v.ID)
	if err != nil {
		return err
	}
	c, err := p.Classifier.Classify(ctx, *v, md)
	if err != nil {
		return fmt.Errorf("classify: %w", err)
	}
	return p.Store.SaveClassification(ctx, v.ID, id, c, p.Classifier.Model())
}

// Reclassify redoes classifications made with another prompt or model.
func (p *Pipeline) Reclassify(ctx context.Context) error {
	unlock, err := p.Store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	list, err := p.Store.Outdated(ctx, p.Classifier.Model())
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range list {
		c, err := p.Classifier.Classify(ctx, a.Video, a.SummaryMD)
		if err == nil {
			err = p.Store.SaveReclassification(ctx, a.ID, c, p.Classifier.Model())
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Video.YouTubeID, err))
		}
	}
	return errors.Join(errs...)
}
