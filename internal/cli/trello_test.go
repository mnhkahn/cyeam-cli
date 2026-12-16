package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mnhkahn/cyeam-cli/internal/trello"
)

func TestFilterTodayCardsUsesLocalDeadlineDate(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 7, 11, 9, 0, 0, 0, loc)
	input := []byte(`[
  {"id":"today","due":"2026-07-11T00:30:00Z","closed":false},
  {"id":"tomorrow","due":"2026-07-11T18:00:00Z","closed":false},
  {"id":"closed","due":"2026-07-11T00:30:00Z","closed":true}
]`)
	output, err := filterTodayCards(input, now)
	if err != nil {
		t.Fatal(err)
	}
	var cards []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(output, &cards); err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].ID != "today" {
		t.Fatalf("cards = %s", output)
	}
}

func TestLocalDayRangeUsesLocalTimezone(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 7, 29, 9, 0, 0, 0, loc)
	start, end, err := localDayRange("", now)
	if err != nil {
		t.Fatal(err)
	}
	if got := start.Format(time.RFC3339); got != "2026-07-29T00:00:00+08:00" {
		t.Fatalf("start = %s", got)
	}
	if got := end.Format(time.RFC3339); got != "2026-07-30T00:00:00+08:00" {
		t.Fatalf("end = %s", got)
	}
}

func TestParseTrelloStatusChangesFiltersCompletionList(t *testing.T) {
	input := []byte(`[
  {
    "type":"updateCard",
    "date":"2026-07-29T02:30:00.000Z",
    "data":{
      "card":{"id":"card-1","name":"完成日报"},
      "listBefore":{"id":"doing","name":"进行中"},
      "listAfter":{"id":"done","name":"已完成"}
    },
    "memberCreator":{"id":"member-1","fullName":"张三","username":"zhangsan"}
  },
  {
    "type":"updateCard",
    "date":"2026-07-29T03:00:00.000Z",
    "data":{
      "card":{"id":"card-2","name":"继续处理"},
      "listBefore":{"id":"todo","name":"待处理"},
      "listAfter":{"id":"doing","name":"进行中"}
    }
  }
]`)
	location := time.FixedZone("UTC+8", 8*60*60)
	changes, err := parseTrelloStatusChanges(input, "done", location)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %#v", changes)
	}
	change := changes[0]
	if change.CardID != "card-1" || change.ToListName != "已完成" || change.ChangedAt != "2026-07-29T02:30:00.000Z" || change.ChangedAtLocal != "2026-07-29T10:30:00+08:00" || change.MemberName != "张三" {
		t.Fatalf("change = %#v", change)
	}
}

func TestFormatTrelloAttachmentWritesOriginalBytes(t *testing.T) {
	outFile := filepath.Join(t.TempDir(), "homework.jpg")
	body, err := formatTrelloAttachment(trello.AttachmentDownload{
		ID:          "attachment-1",
		Name:        "homework.jpg",
		MIMEType:    "image/jpeg",
		ContentType: "image/jpeg",
		Data:        []byte("jpeg-bytes"),
	}, outFile)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != "jpeg-bytes" {
		t.Fatalf("saved = %q", saved)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result["saved_to"] != outFile || result["base64"] != nil {
		t.Fatalf("result = %#v", result)
	}
}

func TestFormatTrelloAttachmentDefaultsToBase64(t *testing.T) {
	body, err := formatTrelloAttachment(trello.AttachmentDownload{
		ID:   "attachment-1",
		Name: "homework.jpg",
		Data: []byte("jpeg-bytes"),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result["base64"] != "anBlZy1ieXRlcw==" || result["saved_to"] != nil {
		t.Fatalf("result = %#v", result)
	}
}

func TestHomeworkCardDescription(t *testing.T) {
	tests := []struct {
		name         string
		taskType     string
		task         string
		desc         string
		link         string
		words        []string
		requirements string
		want         string
	}{
		{
			name:     "empty type without task defaults to normal homework",
			taskType: "",
			want:     "类型: 普通作业",
		},
		{
			name:     "empty type with desc defaults to normal homework",
			taskType: "",
			desc:     "口算 100 题",
			want:     "口算 100 题\n\n类型: 普通作业",
		},
		{
			name:     "empty type with task defaults to normal homework",
			taskType: "",
			task:     "完成第一课练习",
			want:     "类型: 普通作业\n作业内容: 完成第一课练习",
		},
		{
			name:     "normal without task writes default type",
			taskType: "normal",
			desc:     "口算 100 题",
			want:     "口算 100 题\n\n类型: 普通作业",
		},
		{
			name:     "school without task writes type",
			taskType: "school",
			desc:     "预计用时：10",
			want:     "预计用时：10\n\n类型: 学校作业",
		},
		{
			name:     "school homework supports content and link",
			taskType: "school",
			task:     "完成学校练习册",
			link:     "https://example.com/school",
			want:     "类型: 学校作业\n作业内容: 完成学校练习册\n作业链接: [https://example.com/school](https://example.com/school)",
		},
		{
			name:     "school Chinese alias appends description",
			taskType: " 学校作业 ",
			task:     "订正试卷",
			desc:     "预计用时：10",
			want:     "预计用时：10\n\n类型: 学校作业\n作业内容: 订正试卷",
		},
		{
			name:     "course without task writes type",
			taskType: "course",
			want:     "类型: 课程",
		},
		{
			name:     "course homework supports content",
			taskType: "course",
			task:     "完成英语补习班练习",
			want:     "类型: 课程\n作业内容: 完成英语补习班练习",
		},
		{
			name:     "course Chinese alias supports content and link",
			taskType: "课程",
			task:     "完成语文课程练习",
			link:     "https://example.com/course",
			want:     "类型: 课程\n作业内容: 完成语文课程练习\n作业链接: [https://example.com/course](https://example.com/course)",
		},
		{
			name:         "ordinary homework instructions use their own field",
			taskType:     "normal",
			desc:         "预计用时：10",
			task:         "完成第12页",
			requirements: " 写清题号。 ",
			want:         "预计用时：10\n\n作业要求：写清题号。\n\n类型: 普通作业\n作业内容: 完成第12页",
		},
		{
			name:         "arithmetic instructions remain outside the questions",
			taskType:     "arithmetic",
			task:         "1 + 2 =\n3 + 4 =",
			requirements: "写清题号。\r\n  \r\n做完自己检查。",
			want:         "作业要求：写清题号。\n做完自己检查。\n\n作业类型：口算\n作业内容：\n1 + 2 =\n3 + 4 =",
		},
		{
			name:         "preview notes and spoken instructions are separate",
			taskType:     "preview",
			task:         "读课文两遍。",
			requirements: "拍照时拍全。",
			want:         "作业要求：拍照时拍全。\n\n作业类型：预习\n预习要求：\n读课文两遍。",
		},
		{
			name:     "normal homework with supplied link",
			taskType: "normal",
			task:     "完成第一课练习",
			link:     "https://实际的作业网址",
			want:     "类型: 普通作业\n作业内容: 完成第一课练习\n作业链接: [https://实际的作业网址](https://实际的作业网址)",
		},
		{
			name:     "normal homework without link",
			taskType: "normal",
			task:     "完成第一课练习",
			want:     "类型: 普通作业\n作业内容: 完成第一课练习",
		},
		{
			name:     "normal Chinese alias preserves metadata and query parameters",
			taskType: " 普通作业 ",
			task:     " 完成第一课练习 ",
			desc:     "预计 15 分钟；当日第 2 项",
			link:     " https://example.com/homework?lesson=1&student=2#exercise ",
			want:     "预计 15 分钟；当日第 2 项\n\n类型: 普通作业\n作业内容: 完成第一课练习\n作业链接: [https://example.com/homework?lesson=1&student=2#exercise](https://example.com/homework?lesson=1&student=2#exercise)",
		},
		{
			name:     "word memorization writes only the normalized word list",
			taskType: "word_memorization",
			task:     "bedroom， armchair, cushions",
			want:     "作业类型：背单词\n背单词：bedroom, armchair, cushions",
		},
		{
			name:     "word memorization preserves grouped words and phrases",
			taskType: "word_memorization",
			words:    []string{"class", "classmate", "classroom", "bus stop", "train station", "airport"},
			want:     "作业类型：背单词\n背单词：class, classmate, classroom, bus stop, train station, airport",
		},
		{
			name:     "english reading preserves supplied link",
			taskType: "english_reading",
			task:     "/ai/translate?textbook=0&article=4",
			want:     "作业类型：阅读英语\n阅读英语链接：/ai/translate?textbook=0&article=4",
		},
		{
			name:     "english reading preserves the article link and ordered read-aloud phrases",
			taskType: "english_reading",
			task:     "/ai/translate?textbook=0&article=4",
			words:    []string{"robotics", " build our own "},
			want:     "作业类型：阅读英语\n阅读英语链接：/ai/translate?textbook=0&article=4\n读单词：robotics, build our own",
		},
		{
			name:     "typed task appends existing description",
			taskType: "背单词",
			task:     "bedroom",
			desc:     "周五前完成",
			want:     "周五前完成\n\n作业类型：背单词\n背单词：bedroom",
		},
		{
			name:     "preview leaves the requirements field for tablet entry",
			taskType: "preview",
			desc:     "预计用时：10",
			want:     "预计用时：10\n\n作业类型：预习\n预习要求：",
		},
		{
			name:     "preview Chinese alias accepts multiline requirements",
			taskType: "预习",
			task:     " 读第 3 页。\n\n写下两个问题。\n",
			want:     "作业类型：预习\n预习要求：\n读第 3 页。\n\n写下两个问题。",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := homeworkCardDescription(tt.taskType, tt.task, tt.desc, tt.link, tt.requirements, tt.words)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("description = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHomeworkCardDescriptionRejectsInvalidTypedTasks(t *testing.T) {
	for _, tt := range []struct {
		taskType string
		task     string
	}{
		{taskType: "word_memorization"},
		{taskType: "english_reading"},
		{taskType: "arithmetic"},
		{taskType: "口算", task: " \n\t "},
		{taskType: "unknown", task: "anything"},
	} {
		if _, err := homeworkCardDescription(tt.taskType, tt.task, "", "", "", nil); err == nil {
			t.Errorf("homeworkCardDescription(%q, %q) succeeded", tt.taskType, tt.task)
		}
	}
}

func TestHomeworkCardDescriptionRejectsInvalidLinks(t *testing.T) {
	for _, tt := range []struct {
		taskType string
		task     string
		link     string
	}{
		{taskType: "", link: "https://example.com"},
		{taskType: "normal", link: "https://example.com"},
		{taskType: "normal", task: " ", link: "https://example.com"},
		{taskType: "normal", task: "练习", link: "https://example.com\n类型: 口算"},
		{taskType: "school", link: "https://example.com"},
		{taskType: "course", link: "https://example.com"},
		{taskType: "english_reading", task: "/reading", link: "https://example.com"},
		{taskType: "word_memorization", task: "bedroom", link: "https://example.com"},
		{taskType: "arithmetic", task: "1+1=", link: "https://example.com"},
		{taskType: "preview", link: "https://example.com"},
	} {
		if _, err := homeworkCardDescription(tt.taskType, tt.task, "", tt.link, "", nil); err == nil {
			t.Errorf("homeworkCardDescription(%q, %q, empty desc, %q) succeeded", tt.taskType, tt.task, tt.link)
		}
	}
}

func TestHomeworkCardDescriptionRejectsInvalidWordEntries(t *testing.T) {
	for _, tt := range []struct{ taskType, task, word string }{
		{taskType: "normal", word: "class"},
		{taskType: "school", word: "class"},
		{taskType: "course", word: "class"},
		{taskType: "word_memorization", task: "class", word: "classroom"},
		{taskType: "word_memorization", word: " "},
		{taskType: "word_memorization", word: "class,classroom"},
		{taskType: "word_memorization", word: "class\nclassroom"},
	} {
		if _, err := homeworkCardDescription(tt.taskType, tt.task, "", "", "", []string{tt.word}); err == nil {
			t.Errorf("accepted --type %q --task %q --word %q", tt.taskType, tt.task, tt.word)
		}
	}
}

func TestArithmeticCardDescriptionPreservesMultilineQuestions(t *testing.T) {
	for _, taskType := range []string{"arithmetic", "口算", " ARITHMETIC "} {
		t.Run(taskType, func(t *testing.T) {
			questions := []string{"26 + 17 = ___", "54 − 28 = ___", "25÷8＝（ ）……（ ）", "1.5 + 2 = ___"}
			task := "  " + strings.Join(questions, "\r\n") + "\r\n"
			desc := "预计用时: 5\n当日第 2 项"
			got, err := homeworkCardDescription(taskType, task, desc, "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			marker := "作业类型：口算\n作业内容：\n"
			before, content, ok := strings.Cut(got, marker)
			if !ok || before != desc+"\n\n" || content != strings.Join(questions, "\n") {
				t.Fatalf("description lost metadata or question content: %q", got)
			}
		})
	}
}

func TestFilterCardsDueOnMatchesExplicitDate(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*60*60)
	day := time.Date(2026, 7, 10, 0, 0, 0, 0, loc)
	input := []byte(`[
  {"id":"on-day","due":"2026-07-10T15:59:59Z","closed":false},
  {"id":"next-day","due":"2026-07-10T16:00:00Z","closed":false},
  {"id":"day-after","due":"2026-07-11T16:00:00Z","closed":false}
]`)
	output, err := filterCardsDueOn(input, day)
	if err != nil {
		t.Fatal(err)
	}
	var cards []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(output, &cards); err != nil {
		t.Fatal(err)
	}
	if len(cards) != 1 || cards[0].ID != "on-day" {
		t.Fatalf("cards = %s", output)
	}
}

func TestTrelloWithRetryRetriesUntilSuccess(t *testing.T) {
	attempts := 0
	result, err := trelloWithRetry(t.Context(), func(_ context.Context) (string, error) {
		attempts++
		if attempts < 3 {
			return "", errors.New("temporary failure")
		}
		return "ok", nil
	})
	if err != nil || result != "ok" || attempts != 3 {
		t.Fatalf("result = %q, err = %v, attempts = %d", result, err, attempts)
	}
}

func TestTrelloWithRetryGivesUpAfterThreeAttempts(t *testing.T) {
	attempts := 0
	_, err := trelloWithRetry(t.Context(), func(_ context.Context) (string, error) {
		attempts++
		return "", errors.New("always failing")
	})
	if err == nil || attempts != 3 {
		t.Fatalf("err = %v, attempts = %d", err, attempts)
	}
}

func TestSanitizeTrelloFilename(t *testing.T) {
	cases := map[string]string{
		"数学作业.jpg":   "数学作业.jpg",
		" a/b\\c:d ": "a_b_c_d",
		"":           "_",
		"..":         "_",
	}
	for input, want := range cases {
		if got := sanitizeTrelloFilename(input); got != want {
			t.Fatalf("sanitizeTrelloFilename(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestFormatTrelloHomeworkReport(t *testing.T) {
	report := trelloHomeworkReport{
		Date: "2026-08-24",
		Dir:  "homework-2026-08-24",
		Cards: []trelloHomeworkCard{
			{
				Name:     "口算（第37天）",
				ListName: "已完成",
				Attachments: []trelloHomeworkAttachment{
					{
						Name:             "photo.jpg",
						HomeworkPhotoURL: "https://trello.com/1/cards/card-1/attachments/att-1/download/photo.jpg",
						SavedTo:          "homework-2026-08-24/口算（第37天）/photo.webp",
						SizeBytes:        48538,
					},
				},
			},
			{
				Name:     "数学（第37天）",
				ListName: "待完成",
				Attachments: []trelloHomeworkAttachment{
					{Name: "photo2.jpg", Error: "download failed"},
				},
			},
			{Name: "语文（第37天）", ListName: "已完成", Attachments: []trelloHomeworkAttachment{}},
		},
	}
	got := formatTrelloHomeworkReport(report)
	for _, want := range []string{
		"日期: 2026-08-24",
		"卡片数: 3",
		"[已完成] 口算（第37天）",
		"作业附件: photo.jpg (48538 bytes)",
		"本地: homework-2026-08-24/口算（第37天）/photo.webp",
		"链接: https://trello.com/1/cards/card-1/attachments/att-1/download/photo.jpg",
		"作业附件: photo2.jpg (下载失败: download failed)",
		"[已完成] 语文（第37天）\n  (无附件)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("report missing %q:\n%s", want, got)
		}
	}
}

func TestHomeworkDateRange(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, loc)
	for _, tc := range []struct{ day, from, to string }{
		{"2026-10-07", "2026-10-01", "2026-10-07"},
		{"", "2026-10-01", ""},
		{"", "", "2026-10-07"},
		{"", "2026-10-08", "2026-10-07"},
		{"", "2026-02-30", "2026-10-07"},
	} {
		if _, _, err := homeworkDateRange(tc.day, tc.from, tc.to, now); err == nil {
			t.Errorf("accepted invalid range: %+v", tc)
		}
	}
	start, end, err := homeworkDateRange("", "2026-09-30", "2026-10-02", now)
	if err != nil {
		t.Fatal(err)
	}
	if start.Format(time.RFC3339) != "2026-09-30T00:00:00+08:00" || end.Format(time.RFC3339) != "2026-10-03T00:00:00+08:00" {
		t.Fatalf("range = %v — %v", start, end)
	}
	input := []byte(`[
		{"id":"before","due":"2026-09-29T15:59:59Z"},
		{"id":"first","due":"2026-09-29T16:00:00Z","desc":"原题"},
		{"id":"last","due":"2026-10-02T15:59:59Z"},
		{"id":"after","due":"2026-10-02T16:00:00Z"},
		{"id":"closed","due":"2026-10-01T00:00:00Z","closed":true},
		{"id":"missing","due":null},
		{"id":"invalid","due":"bad"}
	]`)
	data, err := filterCardsDueBetween(input, start, end)
	if err != nil {
		t.Fatal(err)
	}
	var cards []struct {
		ID          string `json:"id"`
		Description string `json:"desc"`
	}
	if err := json.Unmarshal(data, &cards); err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 || cards[0].ID != "first" || cards[1].ID != "last" || cards[0].Description != "原题" {
		t.Fatalf("cards = %s", data)
	}
	start, end, err = homeworkDateRange("", "", "", now)
	if err != nil || start.Day() != 7 || end.Day() != 8 {
		t.Fatalf("default range: %v %v %v", start, end, err)
	}
}

// Keep these cases aligned with Android HomeworkWordTaskTest.
func TestHomeworkVocabularyContract(t *testing.T) {
	cases := []struct{ Name, Input, Normalized string }{
		{"lesson-nine", "e-reader, game console, GPS, headphones, laptop, smartphone, tablet, VR headset, hungry, ice cream, lemonade, menu, omelette, piece of cake, sandwich, sauce, strawberry, vegetable, waiter", "e-reader,game console,GPS,headphones,laptop,smartphone,tablet,VR headset,hungry,ice cream,lemonade,menu,omelette,piece of cake,sandwich,sauce,strawberry,vegetable,waiter"},
		{"phrases", "post   office，train station, cell phone", "post office,train station,cell phone"},
		{"annotations", "Post(office), CELL(phone)(手机), camera（相机）, don't, well-known, teacher’s", "Post office,CELL phone,camera,don't,well-known,teacher’s"},
		{"full-width", "cell（phone）（手机）", "cell phone"},
		{"space-is-phrase", "armchair cushions", "armchair cushions"},
		{"empty-items", "bank,, ， museum,", "bank,museum"},
		{"invalid-0", "camera(相机", ""},
		{"invalid-1", "camera()", ""},
		{"invalid-2", "camera(123)", ""},
		{"invalid-3", "hello!", ""},
		{"invalid-4", "ice cream; cake", ""},
		{"invalid-5", "VR2", ""},
		{"invalid-6", "123", ""},
		{"invalid-7", "你好", ""},
		{"invalid-8", "https://www.cyeam.com/ai/translate?words=bank", ""},
		{"invalid-9", "good / bad", ""},
		{"invalid-10", "-reader", ""},
		{"invalid-11", "'hello", ""},
		{"invalid-12", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := homeworkCardDescription("word_memorization", tc.Input, "", "", "", nil)
			if tc.Normalized == "" {
				if err == nil {
					t.Fatalf("accepted unsupported words: %q", tc.Input)
				}
				return
			}
			want := "作业类型：背单词\n背单词：" + strings.ReplaceAll(tc.Normalized, ",", ", ")
			if err != nil || got != want {
				t.Fatalf("got %q, %v; want %q", got, err, want)
			}
			// --word shares the same validation, including English-reading warmups.
			for _, kind := range []string{"word_memorization", "english_reading"} {
				content := ""
				if kind == "english_reading" {
					content = "/ai/translate?textbook=0&article=4"
				}
				entries := strings.FieldsFunc(tc.Input, func(r rune) bool { return r == ',' || r == '，' })
				var nonempty []string
				for _, entry := range entries {
					if strings.TrimSpace(entry) != "" {
						nonempty = append(nonempty, entry)
					}
				}
				got, err := homeworkCardDescription(kind, content, "", "", "", nonempty)
				if err != nil || !strings.HasSuffix(got, strings.ReplaceAll(tc.Normalized, ",", ", ")) {
					t.Fatalf("--word got %q, %v", got, err)
				}
			}
		})
	}
}

func TestHomeworkOrderedWordsRejectUnsupportedVocabulary(t *testing.T) {
	for _, kind := range []string{"word_memorization", "english_reading"} {
		for _, word := range []string{"hello!", "VR2", "中文", "camera(123)", "camera(相机", "https://example.com"} {
			content := ""
			if kind == "english_reading" {
				content = "/ai/translate?textbook=0&article=4"
			}
			if _, err := homeworkCardDescription(kind, content, "", "", "", []string{word}); err == nil {
				t.Errorf("accepted %s word %q", kind, word)
			}
		}
	}
}

func TestEnglishReadingOriginalText(t *testing.T) {
	got, err := homeworkCardDescription("english_reading", "", "预计用时：10", "", "", []string{"tablet"}, "Do you need a break?\na never\nb sometimes")
	if err != nil {
		t.Fatal(err)
	}
	want := "预计用时：10\n\n作业类型：阅读英语\n读单词：tablet\n\n英语原文：\nDo you need a break?\na never\nb sometimes"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := homeworkCardDescription("normal", "", "", "", "", nil, "Hello"); err == nil {
		t.Fatal("expected wrong-type error")
	}
	if _, err := homeworkCardDescription("english_reading", "", "", "", "", nil, strings.Repeat("a", 16384)); err == nil {
		t.Fatal("expected size error")
	}
}

func TestNormalizeHomeworkSubject(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"", ""},
		{"  ", ""},
		{"chinese", "语文"},
		{"语文", "语文"},
		{"math", "数学"},
		{"MATHEMATICS", "数学"},
		{"数学", "数学"},
		{"english", "英语"},
		{"英语", "英语"},
		{"physics", "物理"},
		{"物理", "物理"},
		{"chemistry", "化学"},
		{"化学", "化学"},
		{"biology", "生物"},
		{"生物", "生物"},
		{"history", "历史"},
		{"历史", "历史"},
		{"geography", "地理"},
		{"地理", "地理"},
		{"politics", "政治"},
		{"政治", "政治"},
		{"道法", "政治"},
		{"道德与法治", "政治"},
		{"思想政治", "政治"},
		{"science", "科学"},
		{"科学", "科学"},
		{"pe", "体育"},
		{"sports", "体育"},
		{"体育", "体育"},
		{"体育与健康", "体育"},
		{"music", "音乐"},
		{"音乐", "音乐"},
		{"art", "美术"},
		{"美术", "美术"},
		{"it", "信息技术"},
		{"info_tech", "信息技术"},
		{"info-tech", "信息技术"},
		{"information_technology", "信息技术"},
		{"信息技术", "信息技术"},
		{"信息科技", "信息技术"},
		{"general_tech", "通用技术"},
		{"general-tech", "通用技术"},
		{"通用技术", "通用技术"},
		{"summary", "总结"},
		{"总结", "总结"},
		{"other", "其他"},
		{"其他", "其他"},
		{"其它", "其他"},
	}
	for _, tc := range cases {
		got, err := normalizeHomeworkSubject(tc.input)
		if err != nil {
			t.Errorf("normalizeHomeworkSubject(%q) returned error: %v", tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeHomeworkSubject(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	for _, invalid := range []string{"unknown", "astrology", "normal", "arithmetic"} {
		if _, err := normalizeHomeworkSubject(invalid); err == nil {
			t.Errorf("normalizeHomeworkSubject(%q) succeeded, want error", invalid)
		}
	}
}

func TestParseHomeworkSubject(t *testing.T) {
	cases := []struct {
		desc string
		want string
	}{
		{"", ""},
		{"类型: 普通作业", ""},
		{"学科：语文\n\n类型: 普通作业", "语文"},
		{"打分结果：优\n预计用时：10\n\n学科: math\n\n作业类型：口算\n作业内容：\n1+1=", "数学"},
		{"学科：道德与法治\n类型: 学校作业", "政治"},
		{"学科：围棋\n类型: 课程", "围棋"},
	}
	for _, tc := range cases {
		if got := parseHomeworkSubject(tc.desc); got != tc.want {
			t.Errorf("parseHomeworkSubject(%q) = %q, want %q", tc.desc, got, tc.want)
		}
	}
}

func TestHomeworkCardDescriptionWithSubject(t *testing.T) {
	tests := []struct {
		name         string
		taskType     string
		subject      string
		task         string
		desc         string
		link         string
		requirements string
		words        []string
		want         string
	}{
		{
			name:     "normal with Chinese subject",
			taskType: "normal",
			subject:  "chinese",
			task:     "背诵古诗",
			want:     "学科：语文\n\n类型: 普通作业\n作业内容: 背诵古诗",
		},
		{
			name:         "school with physics subject, desc, and requirements",
			taskType:     "school",
			subject:      "物理",
			desc:         "预计 20 分钟",
			task:         "完成力学练习册第 3 页",
			requirements: "写出受力分析过程。",
			want:         "预计 20 分钟\n\n学科：物理\n\n作业要求：写出受力分析过程。\n\n类型: 学校作业\n作业内容: 完成力学练习册第 3 页",
		},
		{
			name:     "arithmetic with math subject keeps questions at end",
			taskType: "arithmetic",
			subject:  "math",
			desc:     "预计用时: 5",
			task:     "1 + 2 =\n3 + 4 =",
			want:     "预计用时: 5\n\n学科：数学\n\n作业类型：口算\n作业内容：\n1 + 2 =\n3 + 4 =",
		},
		{
			name:     "summary subject with default normal type",
			taskType: "",
			subject:  "summary",
			task:     "整理本周错题",
			want:     "学科：总结\n\n类型: 普通作业\n作业内容: 整理本周错题",
		},
		{
			name:     "word memorization with english subject",
			taskType: "word_memorization",
			subject:  "english",
			words:    []string{"bus stop", "airport"},
			want:     "学科：英语\n\n作业类型：背单词\n背单词：bus stop, airport",
		},
		{
			name:     "pe subject with course type",
			taskType: "course",
			subject:  "pe",
			task:     "跳绳 500 个",
			want:     "学科：体育\n\n类型: 课程\n作业内容: 跳绳 500 个",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := homeworkCardDescriptionWithSubject(tt.taskType, tt.subject, tt.task, tt.desc, tt.link, tt.requirements, tt.words)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("description = %q, want %q", got, tt.want)
			}
		})
	}
	if _, err := homeworkCardDescriptionWithSubject("normal", "invalid_subject", "task", "", "", "", nil); err == nil {
		t.Fatal("expected error for invalid subject")
	}
}

func TestFormatTrelloHomeworkReportIncludesSubject(t *testing.T) {
	report := trelloHomeworkReport{
		Date: "2026-12-16",
		Dir:  "homework-2026-12-16",
		Cards: []trelloHomeworkCard{
			{Name: "练习（第1天）", Subject: "数学", ListName: "待完成"},
		},
	}
	got := formatTrelloHomeworkReport(report)
	if !strings.Contains(got, "  学科: 数学\n") {
		t.Fatalf("report missing subject line:\n%s", got)
	}
}
