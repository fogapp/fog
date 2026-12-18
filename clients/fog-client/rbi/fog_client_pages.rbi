# typed: true

# The typed surface of lib/fog_client/pages.rb. Apps vendor the gem under
# vendor/, which their sorbet/config ignores: copy this file to
# sorbet/rbi/shims/fog_client_pages.rbi when syncing the gem.
module FogClient
  module Pages
    CONTRACT = T.let(T.unsafe(nil), String)
    MAX_TEXT = T.let(T.unsafe(nil), Integer)

    class Reader
      sig { returns(String) }
      def address; end

      sig { returns(String) }
      def sub; end

      sig { returns(T::Array[String]) }
      def roles; end

      sig { returns(T::Boolean) }
      def poster?; end
    end

    class Asked
      sig { returns(String) }
      def path; end

      sig { returns(String) }
      def query; end

      sig { returns(T::Array[Reader]) }
      def readers; end

      sig { returns(Reader) }
      def poster; end

      sig { returns(T::Array[Reader]) }
      def others; end
    end

    class Refused < StandardError
      sig { params(sentence: String, status: Integer).void }
      def initialize(sentence, status: 403); end

      sig { returns(Integer) }
      def status; end
    end

    class Malformed < StandardError; end

    sig { params(blk: T.proc.bind(Router).void).returns(Router) }
    def self.draw(&blk); end

    sig { params(body: T.any(String, T::Hash[String, T.untyped])).returns(Asked) }
    def self.asked(body); end

    class Router
      sig { params(blk: T.nilable(T.proc.bind(Router).void)).void }
      def initialize(&blk); end

      sig do
        params(
          pattern: Regexp,
          kind: T.nilable(String),
          reader: T.proc.bind(Router).params(found: MatchData, asked: Asked).returns(T::Hash[Symbol, T.untyped])
        ).returns(Router)
      end
      def page(pattern, kind: nil, &reader); end

      sig { params(sentence: String).returns(Router) }
      def otherwise(sentence); end

      sig { params(sentence: String, status: Integer).returns(T.noreturn) }
      def refuse(sentence, status: 403); end

      sig { params(body: T.any(String, T::Hash[String, T.untyped])).returns([Integer, T::Hash[String, T.untyped]]) }
      def answer(body); end
    end
  end
end
