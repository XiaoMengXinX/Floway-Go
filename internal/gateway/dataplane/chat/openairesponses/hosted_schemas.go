package openairesponses

import j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

func hostedSchema(text string) *j.Object {
	v, err := j.Parse(text)
	if err != nil {
		panic(err)
	}
	return v.(*j.Object)
}

var webSearchSchema = hostedSchema(`{
  "type": "function",
  "name": "",
  "description": "Accesses OpenAI web search through text and image search, page navigation, screenshots, finance, weather, sports, and time operations. Multiple sub-property arrays may be populated in one call to dispatch several operations in parallel.",
  "parameters": {
    "type": "object",
    "properties": {
      "search_query": {
        "type": "array",
        "description": "Run one or more web searches. Each entry produces an independent search-results list.",
        "items": {
          "type": "object",
          "properties": {
            "q": {
              "type": "string",
              "description": "The search query."
            },
            "recency": {
              "type": "integer",
              "minimum": 0,
              "description": "Limit results to this many recent days."
            },
            "domains": {
              "type": "array",
              "items": {
                "type": "string"
              },
              "description": "Limit results to these domains."
            }
          },
          "required": [
            "q"
          ],
          "additionalProperties": false
        }
      },
      "image_query": {
        "type": "array",
        "description": "Run one or more image searches.",
        "items": {
          "type": "object",
          "properties": {
            "q": {
              "type": "string",
              "description": "The image search query."
            },
            "recency": {
              "type": "integer",
              "minimum": 0,
              "description": "Limit results to this many recent days."
            },
            "domains": {
              "type": "array",
              "items": {
                "type": "string"
              },
              "description": "Limit results to these domains."
            }
          },
          "required": [
            "q"
          ],
          "additionalProperties": false
        }
      },
      "open": {
        "type": "array",
        "description": "Fetch the readable text content of fully qualified URLs.",
        "items": {
          "type": "object",
          "properties": {
            "ref_id": {
              "type": "string",
              "description": "A result reference id or HTTP(S) URL."
            },
            "lineno": {
              "type": "integer",
              "minimum": 0,
              "description": "Line number at which to position the page."
            }
          },
          "required": [
            "ref_id"
          ],
          "additionalProperties": false
        }
      },
      "click": {
        "type": "array",
        "description": "Open numbered links from previously opened pages.",
        "items": {
          "type": "object",
          "properties": {
            "ref_id": {
              "type": "string",
              "description": "Reference id of the page containing the link."
            },
            "id": {
              "type": "integer",
              "minimum": 0,
              "description": "Numbered link id."
            }
          },
          "required": [
            "ref_id",
            "id"
          ],
          "additionalProperties": false
        }
      },
      "find": {
        "type": "array",
        "description": "Find exact case-insensitive matches of \u0060pattern\u0060 inside the page at \u0060ref_id\u0060. Returns up to 10 matches with ~200 characters of surrounding context.",
        "items": {
          "type": "object",
          "properties": {
            "ref_id": {
              "type": "string",
              "description": "An HTTP or HTTPS URL of the page to search inside."
            },
            "pattern": {
              "type": "string",
              "description": "Case-insensitive substring to find."
            }
          },
          "required": [
            "ref_id",
            "pattern"
          ],
          "additionalProperties": false
        }
      },
      "screenshot": {
        "type": "array",
        "description": "Take screenshots of PDF pages.",
        "items": {
          "type": "object",
          "properties": {
            "ref_id": {
              "type": "string",
              "description": "Reference id or URL of the PDF."
            },
            "pageno": {
              "type": "integer",
              "minimum": 0,
              "description": "Zero-indexed PDF page number."
            }
          },
          "required": [
            "ref_id",
            "pageno"
          ],
          "additionalProperties": false
        }
      },
      "finance": {
        "type": "array",
        "description": "Look up market prices for financial assets.",
        "items": {
          "type": "object",
          "properties": {
            "ticker": {
              "type": "string",
              "description": "Ticker symbol."
            },
            "type": {
              "type": "string",
              "enum": [
                "equity",
                "fund",
                "crypto",
                "index"
              ],
              "description": "Asset type."
            },
            "market": {
              "type": "string",
              "description": "ISO 3166-1 alpha-3 country code, OTC, or an empty string for cryptocurrency."
            }
          },
          "required": [
            "ticker",
            "type"
          ],
          "additionalProperties": false
        }
      },
      "weather": {
        "type": "array",
        "description": "Look up weather forecasts.",
        "items": {
          "type": "object",
          "properties": {
            "location": {
              "type": "string",
              "description": "Location in Country, Area, City format."
            },
            "start": {
              "type": "string",
              "description": "Start date in YYYY-MM-DD format."
            },
            "duration": {
              "type": "integer",
              "minimum": 0,
              "description": "Number of forecast days."
            }
          },
          "required": [
            "location"
          ],
          "additionalProperties": false
        }
      },
      "sports": {
        "type": "array",
        "description": "Look up sports schedules and standings.",
        "items": {
          "type": "object",
          "properties": {
            "tool": {
              "type": "string",
              "enum": [
                "sports"
              ]
            },
            "fn": {
              "type": "string",
              "enum": [
                "schedule",
                "standings"
              ]
            },
            "league": {
              "type": "string",
              "enum": [
                "nba",
                "wnba",
                "nfl",
                "nhl",
                "mlb",
                "epl",
                "ncaamb",
                "ncaawb",
                "ipl"
              ]
            },
            "team": {
              "type": "string"
            },
            "opponent": {
              "type": "string"
            },
            "date_from": {
              "type": "string",
              "description": "Start date in YYYY-MM-DD format."
            },
            "date_to": {
              "type": "string",
              "description": "End date in YYYY-MM-DD format."
            },
            "num_games": {
              "type": "integer",
              "minimum": 0
            },
            "locale": {
              "type": "string"
            }
          },
          "required": [
            "fn",
            "league"
          ],
          "additionalProperties": false
        }
      },
      "time": {
        "type": "array",
        "description": "Get the time at one or more UTC offsets.",
        "items": {
          "type": "object",
          "properties": {
            "utc_offset": {
              "type": "string",
              "description": "UTC offset formatted like +03:00."
            }
          },
          "required": [
            "utc_offset"
          ],
          "additionalProperties": false
        }
      },
      "response_length": {
        "type": "string",
        "enum": [
          "short",
          "medium",
          "long"
        ],
        "description": "Requested search response length."
      }
    },
    "additionalProperties": false
  },
  "strict": false
}`)
var imageGenerationSchema = hostedSchema(`{
  "type": "function",
  "name": "",
  "description": "Generate an image from a text description, or edit an attached image per instructions. Use it whenever the user asks for a picture, drawing, illustration, photo, diagram, or any visual, or wants to modify an attached image. Generate directly without asking for confirmation, and do not describe or comment on the image after generating it.",
  "parameters": {
    "type": "object",
    "properties": {
      "prompt": {
        "type": "string",
        "description": "Detailed description of the image to generate or the edit to perform."
      }
    },
    "required": [],
    "additionalProperties": false
  },
  "strict": false
}`)
