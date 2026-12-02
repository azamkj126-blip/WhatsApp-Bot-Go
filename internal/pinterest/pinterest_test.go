package pinterest

import "testing"

func TestExtractCarouselOrStoryImages_CarouselSlots(t *testing.T) {
	pin := map[string]interface{}{
		"id":          "111",
		"is_promoted": false,
		"carousel_data": map[string]interface{}{
			"carousel_slots": []interface{}{
				map[string]interface{}{
					"images": map[string]interface{}{
						"736x":  map[string]interface{}{"url": "https://i.pinimg.com/736x/aa/bb/cc/aabbcc01.jpg"},
						"1200x": map[string]interface{}{"url": "https://i.pinimg.com/1200x/aa/bb/cc/aabbcc01.jpg"},
					},
				},
				map[string]interface{}{
					"image_signature": "11223344556677889900aabbccddeeff",
				},
				map[string]interface{}{
					// Duplicate hash of slot 0 should be deduplicated
					"images": map[string]interface{}{
						"736x": map[string]interface{}{"url": "https://i.pinimg.com/736x/aa/bb/cc/aabbcc01.jpg"},
					},
				},
				map[string]interface{}{
					"images": map[string]interface{}{
						"originals": map[string]interface{}{"url": "https://i.pinimg.com/originals/ff/ee/dd/ffeedd03.jpg"},
					},
				},
			},
		},
	}

	urls := ExtractCarouselOrStoryImages(pin)
	if len(urls) != 3 {
		t.Fatalf("expected 3 unique slide URLs, got %d: %v", len(urls), urls)
	}
	if urls[0] != "https://i.pinimg.com/1200x/aa/bb/cc/aabbcc01.jpg" {
		t.Errorf("expected 1200x preferred over 736x, got %s", urls[0])
	}
	expectedSigURL := "https://i.pinimg.com/736x/11/22/33/11223344556677889900aabbccddeeff.jpg"
	if urls[1] != expectedSigURL {
		t.Errorf("expected signature URL %s, got %s", expectedSigURL, urls[1])
	}
	if urls[2] != "https://i.pinimg.com/originals/ff/ee/dd/ffeedd03.jpg" {
		t.Errorf("expected originals URL, got %s", urls[2])
	}
}

func TestExtractCarouselOrStoryImages_StoryPagesSixSlides(t *testing.T) {
	pages := make([]interface{}, 0, 6)
	sigs := []string{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"cccccccccccccccccccccccccccccccc",
		"dddddddddddddddddddddddddddddddd",
		"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		"ffffffffffffffffffffffffffffffff",
	}
	for i, s := range sigs {
		pages = append(pages, map[string]interface{}{
			"blocks": []interface{}{
				map[string]interface{}{
					"image": map[string]interface{}{
						"images": map[string]interface{}{
							"1200x": map[string]interface{}{
								"url": "https://i.pinimg.com/1200x/00/11/22/" + s + ".jpg",
							},
						},
					},
				},
			},
		})
		_ = i
	}
	pin := map[string]interface{}{
		"id":             "222",
		"story_pin_data": map[string]interface{}{"pages": pages},
	}
	urls := ExtractCarouselOrStoryImages(pin)
	if len(urls) != 6 {
		t.Fatalf("expected all 6 story pages extracted, got %d", len(urls))
	}
}

func TestExtractCarouselOrStoryImages_RejectsSingleAndPromoted(t *testing.T) {
	singlePin := map[string]interface{}{
		"id": "333",
		"images": map[string]interface{}{
			"736x": map[string]interface{}{"url": "https://i.pinimg.com/736x/11/11/11/single.jpg"},
		},
	}
	if urls := ExtractCarouselOrStoryImages(singlePin); len(urls) != 0 {
		t.Fatalf("expected single-image pin to be rejected, got %v", urls)
	}

	promotedCarousel := map[string]interface{}{
		"id":          "444",
		"is_promoted": true,
		"carousel_data": map[string]interface{}{
			"carousel_slots": []interface{}{
				map[string]interface{}{"image_signature": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
				map[string]interface{}{"image_signature": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
			},
		},
	}
	if urls := ExtractCarouselOrStoryImages(promotedCarousel); len(urls) != 0 {
		t.Fatalf("expected promoted carousel to be rejected, got %v", urls)
	}
}

func TestSelectBestMatchingPin_CountPriorityAndSeen(t *testing.T) {
	candidates := []MatchingCandidate{
		{PinID: "p2", URLs: []string{"u1", "u2"}},
		{PinID: "p4", URLs: []string{"u1", "u2", "u3", "u4"}},
		{PinID: "p3a", URLs: []string{"a1", "a2", "a3"}},
		{PinID: "p3b", URLs: []string{"b1", "b2", "b3"}},
	}

	c, urls := SelectBestMatchingPin(candidates, 3, nil)
	if c.PinID != "p3a" || len(urls) != 3 {
		t.Fatalf("expected exact 3-slide p3a, got %+v (%v)", c, urls)
	}

	c2, urls2 := SelectBestMatchingPin(candidates, 3, map[string]bool{"p3a": true})
	if c2.PinID != "p3b" || len(urls2) != 3 {
		t.Fatalf("expected unseen p3b after skipping p3a, got %+v (%v)", c2, urls2)
	}

	c6, urls6 := SelectBestMatchingPin(candidates, 6, nil)
	if c6.PinID != "p4" || len(urls6) != 4 {
		t.Fatalf("expected largest multi-slide fallback p4 (4 slides) when 6 unavailable, got %+v (%v)", c6, urls6)
	}
}

func TestSelectMatchingSets_MultipleSets(t *testing.T) {
	candidates := []MatchingCandidate{
		{PinID: "p2", URLs: []string{"u1", "u2"}},
		{PinID: "p3a", URLs: []string{"a1", "a2", "a3"}},
		{PinID: "p3b", URLs: []string{"b1", "b2", "b3"}},
		{PinID: "p4", URLs: []string{"c1", "c2", "c3", "c4"}},
		{PinID: "p3c", URLs: []string{"d1", "d2", "d3"}},
	}

	sets := SelectMatchingSets(candidates, 3, 4, nil)
	if len(sets) != 4 {
		t.Fatalf("expected 4 sets, got %d: %+v", len(sets), sets)
	}
	// Exact 3-slide sets must come first, then trimmed 4-slide set
	if sets[0].PinID != "p3a" || sets[1].PinID != "p3b" || sets[2].PinID != "p3c" || sets[3].PinID != "p4" {
		t.Fatalf("unexpected set order: %+v", sets)
	}
	for i, s := range sets {
		if len(s.URLs) != 3 {
			t.Errorf("set %d expected 3 URLs, got %d", i, len(s.URLs))
		}
	}
}

func TestParseMatchingCountAndQuery(t *testing.T) {
	countCases := map[string]int{
		"2":   2,
		"/3":  3,
		" 4 ": 4,
		"٥":   5,
		"/٦":  0,
		"6":   0,
		"1":   0,
		"7":   0,
		"abc": 0,
	}
	for input, want := range countCases {
		if got := ParseMatchingCount(input); got != want {
			t.Errorf("ParseMatchingCount(%q) = %d, want %d", input, got, want)
		}
	}

	q, n := ParseMatchingQueryAndCount("anime 3")
	if q != "anime" || n != 3 {
		t.Errorf("got (%q, %d), want (anime, 3)", q, n)
	}
	q, n = ParseMatchingQueryAndCount("4 jjk")
	if q != "jjk" || n != 4 {
		t.Errorf("got (%q, %d), want (jjk, 4)", q, n)
	}
	q, n = ParseMatchingQueryAndCount("mob psycho 100")
	if q != "mob psycho 100" || n != 2 {
		t.Errorf("got (%q, %d), want (mob psycho 100, 2)", q, n)
	}

	queries := buildMatchingSearchQueries("anime", 3)
	if len(queries) == 0 || queries[0] != "anime matching profiles" {
		t.Errorf("expected first query 'anime matching profiles', got %v", queries)
	}
}
