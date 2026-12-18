# frozen_string_literal: true

require "json"

# FogClient::Pages — the provider's half of fog-pages/1
# (fog:docs/pages-contract.md): what one of the app's pages says, for another
# app that was given a link to it.
#
#   # config/initializers/fog_pages.rb
#   require "fog_client/pages"
#   PAGES = FogClient::Pages.draw do
#     page %r{\A/issues/(?<id>\h{8}-\h{4}-\h{4}-\h{4}-\h{12})/?\z}, kind: "issue" do |found, asked|
#       issue = Issue.find_by(id: found[:id]) or refuse("There is no such issue.", status: 404)
#       readers = asked.readers.select { |one| User.by_sub(one.sub)&.can_see?(issue) }
#       refuse("You can't open that issue.") unless readers.include?(asked.poster)
#       { title: issue.title, text: issue.as_text, seen_by: readers }
#     end
#     otherwise "Of Devop, an issue can be read from its link."
#   end
#
#   # POST /fog/pages, behind the app's FOG_API_TOKEN check
#   status, body = PAGES.answer(request.raw_post)
#   render json: body, status: status
#
# A reader answers with what the poster sees: a title, its text, and who of
# those asked about may see it (`seen_by`, readers or addresses). The poster
# is always among them; anybody the app wasn't asked about is dropped. Text is
# cut at 64 KiB. A reader says no with `refuse`, a sentence fog passes on as it
# is: 403 for a poster who may not see the page, 404 for no such page. Any
# other error is the app's own, and is raised.
module FogClient
  module Pages
    CONTRACT = "fog-pages/1"
    MAX_TEXT = 64 * 1024

    # One person a page is read for, as fog vouches for them: their person
    # address, what the app's sign-in knows them by (sub), their roles in it,
    # and whether they gave the link.
    Reader = Struct.new(:address, :sub, :roles, :poster, keyword_init: true) do
      def poster? = !!poster
    end

    # What fog asks: the link's path and query, and whom to read it for.
    Asked = Struct.new(:path, :query, :readers, keyword_init: true) do
      # The person who gave the link: the page is read as they see it.
      def poster = readers.find(&:poster?)

      # Everybody else who will see what is made of it.
      def others = readers.reject(&:poster?)
    end

    # A refusal, with the sentence fog passes on.
    class Refused < StandardError
      attr_reader :status

      def initialize(sentence, status: 403)
        super(sentence)
        @status = status
      end
    end

    # A request fog didn't make.
    class Malformed < StandardError; end

    def self.draw(&) = Router.new(&)

    # Reads fog's request: a JSON string or a Hash.
    def self.asked(body)
      raw = body.is_a?(String) ? JSON.parse(body) : body
      raise Malformed, "a JSON object" unless raw.is_a?(Hash)

      path = raw["path"]
      raise Malformed, "a path" unless path.is_a?(String) && path.start_with?("/")

      readers = Array(raw["for"]).filter_map do |one|
        next unless one.is_a?(Hash) && one["address"].is_a?(String)

        Reader.new(address: one["address"], sub: one["sub"].to_s, roles: Array(one["roles"]).map(&:to_s), poster: one["poster"] == true)
      end
      raise Malformed, "exactly one poster" unless readers.count(&:poster?) == 1

      Asked.new(path: path, query: raw["query"].to_s, readers: readers)
    rescue JSON::ParserError
      raise Malformed, "a JSON object"
    end

    class Router
      Page = Struct.new(:pattern, :kind, :reader)

      def initialize(&)
        @pages = []
        @otherwise = "That page can't be read from its link."
        instance_eval(&) if block_given?
      end

      # A page the app says what it says: its path matched against pattern,
      # the match and the request handed to the block.
      def page(pattern, kind: nil, &reader)
        @pages << Page.new(pattern, kind, reader)
        self
      end

      # What to say of a path no page matches: what can be read.
      def otherwise(sentence)
        @otherwise = sentence
        self
      end

      def refuse(sentence, status: 403) = raise(Refused.new(sentence, status: status))

      # Fog's request answered: [status, body], body a Hash to render as JSON.
      def answer(body)
        asked = Pages.asked(body)
        found = nil
        page = @pages.find { |one| (found = one.pattern.match(asked.path)) }
        return [ 404, { "errors" => [ @otherwise ] } ] if page.nil?

        said = instance_exec(found, asked, &page.reader)
        [ 200, shape(said, page.kind, asked) ]
      rescue Refused => e
        [ e.status, { "errors" => [ e.message ] } ]
      rescue Malformed => e
        [ 400, { "errors" => [ "fog-pages/1 asks with #{e.message}" ] } ]
      end

      private

      def shape(said, kind, asked)
        said = said.transform_keys(&:to_s)
        text = said["text"].to_s
        text = "#{text.byteslice(0, MAX_TEXT).scrub('')}…" if text.bytesize > MAX_TEXT
        asked_for = asked.readers.map(&:address)
        seen = Array(said["seen_by"]).map { |one| one.is_a?(Reader) ? one.address : one.to_s }
        seen_by = ([ asked.poster.address ] + seen).uniq & asked_for
        out = { "title" => said["title"].to_s, "text" => text, "seen_by" => seen_by }
        out["kind"] = (said["kind"] || kind).to_s if said["kind"] || kind
        out["updated_at"] = said["updated_at"].respond_to?(:iso8601) ? said["updated_at"].iso8601 : said["updated_at"].to_s if said["updated_at"]
        out
      end
    end
  end
end
