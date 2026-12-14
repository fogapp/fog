# typed: true

# The typed surface of lib/fog_client/database_outage.rb. Apps vendor the gem
# under vendor/, which their sorbet/config ignores: copy this file to
# sorbet/rbi/shims/fog_client_database_outage.rbi when syncing the gem.
module FogClient
  module DatabaseOutage
    RETRY_AFTER = T.let(T.unsafe(nil), Integer)
    JOB_WAIT = T.let(T.unsafe(nil), Integer)
    JOB_ATTEMPTS = T.let(T.unsafe(nil), Integer)
    MESSAGE = T.let(T.unsafe(nil), String)

    sig { params(app: T.untyped).void }
    def self.install(app); end

    sig { params(error: T.nilable(Exception)).returns(T::Boolean) }
    def self.lost?(error); end

    sig { returns(T::Array[T.class_of(StandardError)]) }
    def self.job_errors; end

    class Middleware
      sig { params(app: T.untyped).void }
      def initialize(app); end

      sig { params(env: T::Hash[String, T.untyped]).returns(T.untyped) }
      def call(env); end
    end

    module Job; end
  end
end
