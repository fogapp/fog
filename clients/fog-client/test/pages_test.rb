# frozen_string_literal: true

require "minitest/autorun"
require "json"
require_relative "../lib/fog_client/pages"

class PagesTest < Minitest::Test
  DAVE = "person:01HOME/01DAVE"
  ERIN = "person:01HOME/01ERIN"
  KIM = "person:01HOME/01KIM"

  ISSUES = { "7" => { title: "Checkout fails", text: "State: investigating.", readers: [ DAVE, KIM ] } }.freeze

  def router
    FogClient::Pages.draw do
      page %r{\A/issues/(?<id>\d+)/?\z}, kind: "issue" do |found, asked|
        issue = ISSUES[found[:id]] or refuse("There is no such issue.", status: 404)
        refuse("You can't open that issue.") unless issue[:readers].include?(asked.poster.address)
        { title: issue[:title], text: issue[:text], seen_by: asked.readers.select { |one| issue[:readers].include?(one.address) } + [ "person:01HOME/01MADEUP" ] }
      end
      page %r{\A/big\z} do |_found, _asked|
        { title: "Big", text: "é" * FogClient::Pages::MAX_TEXT, updated_at: Time.utc(2026, 12, 17, 9, 12) }
      end
      otherwise "Of Devop, an issue can be read from its link."
    end
  end

  def ask(path, poster: DAVE, others: [ ERIN, KIM ])
    JSON.generate("path" => path, "for" => [ { "address" => poster, "sub" => poster, "roles" => [ "member" ], "poster" => true } ] +
      others.map { |one| { "address" => one, "sub" => one, "roles" => [ "member" ] } })
  end

  def test_what_a_page_says_as_the_poster_sees_it_and_who_else_may
    status, body = router.answer(ask("/issues/7"))
    assert_equal 200, status
    assert_equal({ "title" => "Checkout fails", "text" => "State: investigating.", "kind" => "issue", "seen_by" => [ DAVE, KIM ] }, body)
  end

  def test_the_poster_is_always_among_who_may_see_it_and_nobody_unasked
    router = FogClient::Pages.draw { page(%r{\A/x\z}) { |_f, _a| { title: "X", text: "x", seen_by: [ "person:01HOME/01STRANGER" ] } } }
    _status, body = router.answer(ask("/x"))
    assert_equal [ DAVE ], body["seen_by"]
  end

  def test_a_refusal_is_its_sentence
    assert_equal [ 403, { "errors" => [ "You can't open that issue." ] } ], router.answer(ask("/issues/7", poster: ERIN, others: [ DAVE ]))
    assert_equal [ 404, { "errors" => [ "There is no such issue." ] } ], router.answer(ask("/issues/8"))
    assert_equal [ 404, { "errors" => [ "Of Devop, an issue can be read from its link." ] } ], router.answer(ask("/settings"))
  end

  def test_long_text_is_cut_whole_characters
    status, body = router.answer(ask("/big"))
    assert_equal 200, status
    assert body["text"].valid_encoding?
    assert body["text"].end_with?("…")
    assert_operator body["text"].bytesize, :<=, FogClient::Pages::MAX_TEXT + "…".bytesize
    assert_equal "2026-12-17T09:12:00Z", body["updated_at"]
  end

  def test_what_fog_did_not_ask_is_refused
    assert_equal 400, router.answer("not json").first
    assert_equal 400, router.answer(JSON.generate("path" => "issues/7", "for" => [])).first
    assert_equal 400, router.answer(JSON.generate("path" => "/issues/7", "for" => [ { "address" => DAVE } ])).first
  end

  def test_the_request_as_read
    asked = FogClient::Pages.asked(JSON.parse(ask("/issues/7?x")))
    assert_equal DAVE, asked.poster.address
    assert_equal [ ERIN, KIM ], asked.others.map(&:address)
    assert_equal [ "member" ], asked.poster.roles
  end
end
